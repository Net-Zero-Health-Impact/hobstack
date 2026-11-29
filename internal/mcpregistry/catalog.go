package mcpregistry

// Local catalog of the MCP registry: a copy of the registry in a separate SQLite file
// (~/.hobstack/mcp-registry.db), synced from the registry, where search runs locally.
// The raw registry entry is kept; normalize is applied at search time, so new command-building
// rules show up without a new download.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

// catalogVersion is the schema version (PRAGMA user_version); any other value in the file => the file is rebuilt.
const catalogVersion = 1

const catalogSchema = `
CREATE TABLE servers (name TEXT PRIMARY KEY, version TEXT NOT NULL, title TEXT NOT NULL DEFAULT '',
  description TEXT NOT NULL DEFAULT '', search TEXT NOT NULL, entry TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE INDEX servers_updated ON servers(updated_at DESC, name);
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
`

const (
	syncPageLimit  = 100 // servers per page when syncing
	searchPageSize = 30  // results per page when searching
	maxSearchWords = 8
	// syncEvery: how long until an update is needed again
	syncEvery = 24 * time.Hour
	// overlap: the update also asks for the last hour before the previous sync, so nothing is lost at the boundary
	overlap = time.Hour
)

// ErrSyncRunning: a sync is already running.
var ErrSyncRunning = errors.New("catalog sync already running")

// ErrBadCursor: the search cursor is not a number >= 0.
var ErrBadCursor = errors.New("invalid cursor")

// CatalogStatus is the state of the catalog, shown in the UI.
type CatalogStatus struct {
	State     string     `json:"state"`     // "building" | "ready"
	Count     int        `json:"count"`     // how many servers are in the catalog
	UpdatedAt *time.Time `json:"updatedAt"` // last_sync_at; nil while "building"
	Syncing   bool       `json:"syncing"`
	LastError *string    `json:"lastError"`
}

// Catalog is the local catalog; safe to use from several goroutines.
type Catalog struct {
	db      *sql.DB
	baseURL string

	// fields changed in tests
	pause       time.Duration   // pause between pages
	retryDelays []time.Duration // wait before each retry (len = number of retries)
	http        *http.Client
	now         func() time.Time

	syncMu  sync.Mutex // only one sync at a time (TryLock)
	syncing atomic.Bool
}

// OpenCatalog opens (or creates) the catalog at path. If the file has a different schema
// version, it deletes it and rebuilds it empty (it is only a copy of the registry, downloaded again).
func OpenCatalog(path, baseURL string) (*Catalog, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, v, err := openCatalogDB(path)
	if err != nil {
		// corrupt file (not SQLite): we delete it once and start from scratch
		if err := removeCatalogFiles(path); err != nil {
			return nil, err
		}
		if db, v, err = openCatalogDB(path); err != nil {
			return nil, err
		}
	}
	if v != catalogVersion {
		// new file (version 0) or unknown schema: start from scratch
		db.Close()
		if err := removeCatalogFiles(path); err != nil {
			return nil, err
		}
		if db, _, err = openCatalogDB(path); err != nil {
			return nil, err
		}
		if _, err := db.Exec(catalogSchema + fmt.Sprintf("PRAGMA user_version = %d;", catalogVersion)); err != nil {
			db.Close()
			return nil, fmt.Errorf("create catalog schema: %w", err)
		}
	}
	return &Catalog{
		db:          db,
		baseURL:     baseURL,
		pause:       250 * time.Millisecond,
		retryDelays: []time.Duration{2 * time.Second, 10 * time.Second, 30 * time.Second},
		http:        &http.Client{Timeout: 60 * time.Second},
		now:         time.Now,
	}, nil
}

// removeCatalogFiles deletes the catalog file and its WAL files.
func removeCatalogFiles(path string) error {
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// openCatalogDB: the same DSN as in store (WAL, busy_timeout), a single connection.
// It also returns user_version; any error (e.g. the file is not SQLite) closes the database.
func openCatalogDB(path string) (*sql.DB, int, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, 0, err
	}
	db.SetMaxOpenConns(1)
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		db.Close()
		return nil, 0, err
	}
	return db, v, nil
}

// Close closes the file.
func (c *Catalog) Close() error {
	return c.db.Close()
}

// --- meta ---

// execer is what *sql.DB and *sql.Tx have in common for writes.
type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func (c *Catalog) getMeta(key string) (string, bool, error) {
	var v string
	err := c.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v, true, nil
}

func setMeta(ex execer, key, value string) error {
	_, err := ex.Exec(`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func deleteMeta(ex execer, keys ...string) error {
	for _, k := range keys {
		if _, err := ex.Exec(`DELETE FROM meta WHERE key = ?`, k); err != nil {
			return err
		}
	}
	return nil
}

// Ready: the first sync has finished (full_done = 1).
func (c *Catalog) Ready() bool {
	v, _, err := c.getMeta("full_done")
	return err == nil && v == "1"
}

// lastSync returns last_sync_at; ok=false if it is missing or cannot be read.
func (c *Catalog) lastSync() (time.Time, bool) {
	v, ok, err := c.getMeta("last_sync_at")
	if err != nil || !ok {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// Due: a sync is needed (first sync unfinished or the last one older than 24 h).
func (c *Catalog) Due(now time.Time) bool {
	if !c.Ready() {
		return true
	}
	last, ok := c.lastSync()
	return !ok || now.Sub(last) > syncEvery
}

// Status reads the state from the file; read errors give empty values (it is only for display).
func (c *Catalog) Status() CatalogStatus {
	st := CatalogStatus{State: "building", Syncing: c.syncing.Load()}
	c.db.QueryRow(`SELECT count(*) FROM servers`).Scan(&st.Count)
	if c.Ready() {
		st.State = "ready"
		if t, ok := c.lastSync(); ok {
			st.UpdatedAt = &t
		}
	}
	if v, ok, err := c.getMeta("last_error"); err == nil && ok {
		st.LastError = &v
	}
	return st
}

// --- sync ---

// Sync does the first sync (or continues it from full_cursor) if not ready, otherwise the update.
// On error it saves last_error and returns it; data already written stays.
func (c *Catalog) Sync(ctx context.Context) error {
	if !c.syncMu.TryLock() {
		return ErrSyncRunning
	}
	defer c.syncMu.Unlock()
	c.syncing.Store(true)
	defer c.syncing.Store(false)

	// whole seconds, so the saved value (RFC3339) is exactly the start of the sync
	start := c.now().UTC().Truncate(time.Second)
	var err error
	if c.Ready() {
		err = c.update(ctx, start)
	} else {
		err = c.fullSync(ctx, start)
	}
	if err != nil {
		// when the app stops (context canceled) we do not record an error: it is not a registry problem
		if ctx.Err() == nil {
			c.saveError(err)
		}
		return err
	}
	return nil
}

func (c *Catalog) saveError(err error) {
	tx, txErr := c.db.Begin()
	if txErr != nil {
		return
	}
	defer tx.Rollback()
	if setMeta(tx, "last_error", err.Error()) != nil ||
		setMeta(tx, "last_error_at", c.now().UTC().Format(time.RFC3339)) != nil {
		return
	}
	tx.Commit()
}

// fullSync: version=latest, page by page from full_cursor. Each page is written in a
// transaction together with the next cursor, so an error / a restart continues where it left off.
// full_started (the start of the first attempt) is saved once and becomes last_sync_at at the end,
// so the update does not miss what changed between attempts.
func (c *Catalog) fullSync(ctx context.Context, start time.Time) error {
	if _, ok, err := c.getMeta("full_started"); err != nil {
		return err
	} else if !ok {
		if err := setMeta(c.db, "full_started", start.Format(time.RFC3339)); err != nil {
			return err
		}
	}
	cursor, _, err := c.getMeta("full_cursor")
	if err != nil {
		return err
	}
	restarted := false
	for first := true; ; first = false {
		if !first {
			if err := sleepCtx(ctx, c.pause); err != nil {
				return err
			}
		}
		q := url.Values{}
		q.Set("version", "latest")
		q.Set("limit", strconv.Itoa(syncPageLimit))
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		entries, next, err := c.fetchPage(ctx, q)
		var se *statusError
		if err != nil && cursor != "" && !restarted && errors.As(err, &se) && isClientError(se.Code) {
			// the saved cursor is no longer valid (e.g. the registry changed): start again from the first
			// page, only once; rows already written stay (upsert)
			restarted = true
			if err := deleteMeta(c.db, "full_cursor"); err != nil {
				return err
			}
			cursor = ""
			continue
		}
		if err != nil {
			return err
		}
		if next != "" && next == cursor {
			return fmt.Errorf("%w: registry returned the same cursor again", ErrUnavailable)
		}

		tx, err := c.db.Begin()
		if err != nil {
			return err
		}
		if err := writeFullPage(tx, entries, next); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		if next == "" {
			return nil
		}
		cursor = next
	}
}

// isClientError: 4xx, except 429 (too many requests, retried).
func isClientError(code int) bool {
	return code >= 400 && code < 500 && code != http.StatusTooManyRequests
}

// writeFullPage writes a page of the first sync and the next cursor (or the end).
func writeFullPage(tx *sql.Tx, entries []rawEntry, next string) error {
	for _, e := range entries {
		// deprecated is treated as deleted in the catalog (normalize accepts it for the live client)
		if isGone(e.entry) {
			continue
		}
		if _, ok := normalize(e.entry); !ok {
			continue
		}
		if err := upsertEntry(tx, e.entry, e.raw); err != nil {
			return err
		}
	}
	if next != "" {
		return setMeta(tx, "full_cursor", next)
	}
	// last page: the catalog is ready; last_sync_at = start of the first attempt
	if _, err := tx.Exec(`INSERT INTO meta (key, value) SELECT 'last_sync_at', value FROM meta WHERE key = 'full_started'
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`); err != nil {
		return err
	}
	if err := setMeta(tx, "full_done", "1"); err != nil {
		return err
	}
	return deleteMeta(tx, "full_cursor", "full_started", "last_error", "last_error_at")
}

// update asks for what changed since the last sync (with one hour of overlap), all pages.
func (c *Catalog) update(ctx context.Context, start time.Time) error {
	last, ok := c.lastSync()
	if !ok {
		return errors.New("catalog has no valid last_sync_at")
	}
	since := last.Add(-overlap).UTC().Format(time.RFC3339)
	cursor := ""
	for first := true; ; first = false {
		if !first {
			if err := sleepCtx(ctx, c.pause); err != nil {
				return err
			}
		}
		q := url.Values{}
		q.Set("updated_since", since)
		q.Set("limit", strconv.Itoa(syncPageLimit))
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		entries, next, err := c.fetchPage(ctx, q)
		if err != nil {
			return err
		}
		if next != "" && next == cursor {
			return fmt.Errorf("%w: registry returned the same cursor again", ErrUnavailable)
		}

		tx, err := c.db.Begin()
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := applyUpdate(tx, e); err != nil {
				tx.Rollback()
				return err
			}
		}
		if next == "" {
			err = setMeta(tx, "last_sync_at", start.Format(time.RFC3339))
			if err == nil {
				err = deleteMeta(tx, "last_error", "last_error_at")
			}
			if err != nil {
				tx.Rollback()
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		if next == "" {
			return nil
		}
		cursor = next
	}
}

// applyUpdate applies an entry from the update:
//   - deleted / deprecated on the latest version -> the row is deleted by name (any version);
//   - deleted / deprecated on an old version -> deleted only if it is the version in the catalog;
//   - empty or unknown status = active (as in the first sync);
//   - active + latest + normalize accepts it -> upsert (the new version replaces the row);
//   - active + latest but normalize rejects it -> the row is deleted by name (any version),
//     because the version in the catalog is no longer the latest;
//   - otherwise (isLatest=false, an old version) -> nothing.
//
// Without the official _meta the entry counts as active + latest; missing isLatest = latest (as in normalize).
func applyUpdate(tx *sql.Tx, e rawEntry) error {
	status, latest := "active", true
	if o := e.entry.Meta.Official; o != nil {
		status = o.Status
		if !isGone(e.entry) {
			status = "active"
		}
		latest = o.IsLatest == nil || *o.IsLatest
	}
	switch {
	case isGone(e.entry) && latest:
		_, err := tx.Exec(`DELETE FROM servers WHERE name = ?`, e.entry.Server.Name)
		return err
	case isGone(e.entry):
		return deleteVersion(tx, e.entry.Server.Name, e.entry.Server.Version)
	case status == "active" && latest:
		if _, ok := normalize(e.entry); ok {
			return upsertEntry(tx, e.entry, e.raw)
		}
		_, err := tx.Exec(`DELETE FROM servers WHERE name = ?`, e.entry.Server.Name)
		return err
	}
	return nil
}

// isGone: the entry is deleted or deprecated (for the catalog, the same).
func isGone(e apiEntry) bool {
	o := e.Meta.Official
	return o != nil && (o.Status == "deleted" || o.Status == "deprecated")
}

func deleteVersion(ex execer, name, version string) error {
	_, err := ex.Exec(`DELETE FROM servers WHERE name = ? AND version = ?`, name, version)
	return err
}

// upsertEntry writes (or replaces) the server's row; raw is the entry's JSON (server + _meta).
func upsertEntry(ex execer, e apiEntry, raw []byte) error {
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return err
	}
	s := e.Server
	search := strings.ToLower(s.Name + " " + s.Title + " " + s.Description)
	updated := ""
	if e.Meta.Official != nil {
		updated = e.Meta.Official.UpdatedAt
	}
	_, err := ex.Exec(`INSERT INTO servers (name, version, title, description, search, entry, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET version = excluded.version, title = excluded.title,
		  description = excluded.description, search = excluded.search, entry = excluded.entry,
		  updated_at = excluded.updated_at`,
		s.Name, s.Version, s.Title, s.Description, search, compact.String(), updated)
	return err
}

// rawEntry is an entry from the registry: decoded (for rules) and raw (for the entry column).
type rawEntry struct {
	entry apiEntry
	raw   []byte
}

// fetchPage requests a page, with retries (retryDelays). Entries that cannot be decoded are skipped.
func (c *Catalog) fetchPage(ctx context.Context, q url.Values) ([]rawEntry, string, error) {
	for attempt := 0; ; attempt++ {
		entries, next, err := c.fetchPageOnce(ctx, q)
		if err == nil {
			return entries, next, nil
		}
		var se *statusError
		if errors.As(err, &se) && isClientError(se.Code) {
			return nil, "", err // a 4xx is not fixed by retrying
		}
		if attempt >= len(c.retryDelays) || ctx.Err() != nil {
			return nil, "", err
		}
		if err := sleepCtx(ctx, c.retryDelays[attempt]); err != nil {
			return nil, "", err
		}
	}
}

func (c *Catalog) fetchPageOnce(ctx context.Context, q url.Values) ([]rawEntry, string, error) {
	body, err := getPage(ctx, c.http, c.baseURL, q)
	if err != nil {
		return nil, "", err
	}
	var page struct {
		Servers  []json.RawMessage `json:"servers"`
		Metadata struct {
			NextCursor string `json:"nextCursor"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, "", fmt.Errorf("%w: invalid response: %v", ErrUnavailable, err)
	}
	out := make([]rawEntry, 0, len(page.Servers))
	for _, raw := range page.Servers {
		var e apiEntry
		if json.Unmarshal(raw, &e) != nil || e.Server.Name == "" {
			continue
		}
		out = append(out, rawEntry{entry: e, raw: raw})
	}
	return out, page.Metadata.NextCursor, nil
}

// sleepCtx waits for d or until the context is canceled.
func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// --- search ---

// Search searches the catalog: each word (max 8) must appear in the name / title / description.
// Order: the name (the segment after the last "/") equal to the text, then names containing the first
// word, then the rest; within each group the newest first. The cursor is the offset ("" = 0).
//
// Limitation: 31 rows are read (the 31st shows that a next page exists), and rows that
// normalize now rejects are skipped, so a page may have fewer than 30 results.
// Nothing is lost: the next page always starts at offset+30.
func (c *Catalog) Search(query, cursor string) ([]Server, string, error) {
	offset := 0
	if cursor != "" {
		n, err := strconv.Atoi(cursor)
		if err != nil || n < 0 {
			return nil, "", ErrBadCursor
		}
		offset = n
	}
	words := strings.Fields(strings.ToLower(query))
	if len(words) > maxSearchWords {
		words = words[:maxSearchWords]
	}

	// instr instead of LIKE: % and _ are not special; values go only as parameters
	var where []string
	var args []any
	for _, w := range words {
		where = append(where, "instr(search, ?) > 0")
		args = append(args, w)
	}
	sqlText := `SELECT entry FROM servers`
	if len(where) > 0 {
		sqlText += " WHERE " + strings.Join(where, " AND ")
	}
	order := "updated_at DESC, name"
	if len(words) > 0 {
		whole := strings.Join(words, " ")
		// the segment after the last "/" has no "/", so a text with "/" cannot be equal to it.
		// Limitation: SQLite's lower() changes only ASCII letters, and the text goes through
		// strings.ToLower; for names with non-ASCII letters the exact match may be missing.
		exact := "0"
		if !strings.Contains(whole, "/") {
			suffix := "/" + whole
			exact = "(lower(name) = ? OR substr(lower(name), -?) = ?)"
			args = append(args, whole, utf8.RuneCountInString(suffix), suffix)
		}
		order = exact + " DESC, (instr(lower(name), ?) > 0) DESC, " + order
		args = append(args, words[0])
	}
	sqlText += " ORDER BY " + order + " LIMIT ? OFFSET ?"
	args = append(args, searchPageSize+1, offset)

	rows, err := c.db.Query(sqlText, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	out := []Server{}
	n := 0
	for rows.Next() {
		n++
		var entry string
		if err := rows.Scan(&entry); err != nil {
			return nil, "", err
		}
		if n > searchPageSize {
			continue // row 31 only shows that another page exists
		}
		var e apiEntry
		if json.Unmarshal([]byte(entry), &e) != nil {
			continue
		}
		if s, ok := normalize(e); ok {
			out = append(out, s)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if n > searchPageSize {
		next = strconv.Itoa(offset + searchPageSize)
	}
	return out, next, nil
}
