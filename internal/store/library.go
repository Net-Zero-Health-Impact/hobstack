package store

import (
	"database/sql"
	"encoding/json"
	"time"
)

// The kinds of Library items.
const (
	KindTool  = "tool"
	KindSkill = "skill"
	KindMCP   = "mcp"
)

// The states of a Library item.
const (
	ItemProposed    = "proposed"
	ItemPublished   = "published"
	ItemDeclined    = "declined"
	ItemUnpublished = "unpublished"
)

// LibraryItem is a tool, a skill or an MCP server reused across projects.
type LibraryItem struct {
	ID              int64      `json:"id"`
	Kind            string     `json:"kind"`
	Name            string     `json:"name"`
	Description     string     `json:"description"`
	Status          string     `json:"status"`
	SourceProjectID int64      `json:"sourceProjectId"`
	SourceTaskID    int64      `json:"sourceTaskId"`
	MadeByAgentID   int64      `json:"madeByAgentId"`
	MadeBy          string     `json:"madeBy"` // name at the time of the proposal, "You" for the user
	Needs           []string   `json:"needs"`
	Secrets         []string   `json:"secrets"`
	Transport       string     `json:"transport"` // mcp: "local" | "remote"
	URL             string     `json:"url"`
	Command         string     `json:"command"`
	Args            []string   `json:"args"`
	Entry           string     `json:"entry"`      // tool: the file that gets run
	ToolNames       []string   `json:"toolNames"`  // mcp: the exposed tools (from probes)
	IsDefault       bool       `json:"isDefault"`  // on in all projects (while published), except those that turned it off
	AlwaysLoad      bool       `json:"alwaysLoad"` // skill: agents load it on every run (the project may choose otherwise)
	Auth            string     `json:"auth"`       // mcp remote: "" or AuthOAuth (sign-in through OAuth)
	CreatedAt       time.Time  `json:"createdAt"`
	PublishedAt     *time.Time `json:"publishedAt"`
}

// LibraryVersion is a saved version (on disk, in Dir) of an item.
type LibraryVersion struct {
	ID        int64     `json:"id"`
	ItemID    int64     `json:"itemId"`
	Version   string    `json:"version"`
	Dir       string    `json:"dir"`
	Files     int       `json:"files"`
	Lines     int       `json:"lines"`
	Note      string    `json:"note"`
	CreatedAt time.Time `json:"createdAt"`
}

// LibraryInstall: an item installed in a project, on a version.
type LibraryInstall struct {
	ProjectID int64 `json:"projectId"`
	ItemID    int64 `json:"itemId"`
	VersionID int64 `json:"versionId"`
	Enabled   bool  `json:"enabled"`
	// FromDefault: virtual install, coming from a default item (no row in library_installs)
	FromDefault bool `json:"fromDefault"`
}

// LibraryUse: one use of the item in a task.
type LibraryUse struct {
	TaskID int64     `json:"taskId"`
	Number int       `json:"number"`
	Title  string    `json:"title"`
	Agent  string    `json:"agent"`
	At     time.Time `json:"at"`
}

const libraryItemCols = `id, kind, name, description, status, source_project_id, source_task_id, made_by_agent_id, made_by,
	needs, secrets, transport, url, command, args, entry, tool_names, created_at, published_at, is_default, always_load, auth`

// jsonList serializes a list; nil becomes [].
func jsonList(l []string) string {
	if l == nil {
		l = []string{}
	}
	b, _ := json.Marshal(l)
	return string(b)
}

// parseList decodes a JSON list; the result is never nil.
func parseList(s string) []string {
	l := []string{}
	_ = json.Unmarshal([]byte(s), &l)
	if l == nil {
		l = []string{}
	}
	return l
}

func scanLibraryItem(sc scanner) (LibraryItem, error) {
	var it LibraryItem
	var src, task, agent sql.NullInt64
	var needs, secrets, args, tools, created string
	var published sql.NullString
	err := sc.Scan(&it.ID, &it.Kind, &it.Name, &it.Description, &it.Status, &src, &task, &agent, &it.MadeBy,
		&needs, &secrets, &it.Transport, &it.URL, &it.Command, &args, &it.Entry, &tools, &created, &published, &it.IsDefault, &it.AlwaysLoad, &it.Auth)
	if err == sql.ErrNoRows {
		return it, ErrNotFound
	}
	if err != nil {
		return it, err
	}
	it.SourceProjectID, it.SourceTaskID, it.MadeByAgentID = src.Int64, task.Int64, agent.Int64
	it.Needs, it.Secrets, it.Args, it.ToolNames = parseList(needs), parseList(secrets), parseList(args), parseList(tools)
	it.CreatedAt = parseTime(created)
	if published.Valid {
		t := parseTime(published.String)
		it.PublishedAt = &t
	}
	return it, nil
}

// AddLibraryItem inserts the item and fills in its id and date.
// ErrConflict if the same kind and name already exist.
func (s *Store) AddLibraryItem(it *LibraryItem) error {
	created := now()
	var published any
	if it.Status == ItemPublished {
		published = created
	}
	res, err := s.db.Exec(`INSERT INTO library_items (kind, name, description, status, source_project_id, source_task_id,
		made_by_agent_id, made_by, needs, secrets, transport, url, command, args, entry, tool_names, created_at, published_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		it.Kind, it.Name, it.Description, it.Status, nullID(it.SourceProjectID), nullID(it.SourceTaskID),
		nullID(it.MadeByAgentID), it.MadeBy, jsonList(it.Needs), jsonList(it.Secrets), it.Transport, it.URL, it.Command,
		jsonList(it.Args), it.Entry, jsonList(it.ToolNames), created, published)
	if isUnique(err) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	it.ID, _ = res.LastInsertId()
	it.CreatedAt = parseTime(created)
	if published != nil {
		t := it.CreatedAt
		it.PublishedAt = &t
	}
	return nil
}

// GetLibraryItem returns the item by id. ErrNotFound if it does not exist.
func (s *Store) GetLibraryItem(id int64) (LibraryItem, error) {
	return scanLibraryItem(s.db.QueryRow(`SELECT `+libraryItemCols+` FROM library_items WHERE id = ?`, id))
}

// FindLibraryItem looks up by kind and name. ErrNotFound if it does not exist.
func (s *Store) FindLibraryItem(kind, name string) (LibraryItem, error) {
	return scanLibraryItem(s.db.QueryRow(`SELECT `+libraryItemCols+` FROM library_items WHERE kind = ? AND name = ?`, kind, name))
}

// ListLibraryItemsAnyStatus: all items of a kind, in any state (including declined / unpublished),
// e.g. for "In library" at Install, where any taken name gives 409.
func (s *Store) ListLibraryItemsAnyStatus(kind string) ([]LibraryItem, error) {
	rows, err := s.db.Query(`SELECT `+libraryItemCols+` FROM library_items WHERE kind = ? ORDER BY id`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LibraryItem{}
	for rows.Next() {
		it, err := scanLibraryItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ListLibraryItems: kind "" = all; without declined and unpublished (they disappear from Library); proposals first, then by name.
func (s *Store) ListLibraryItems(kind string) ([]LibraryItem, error) {
	rows, err := s.db.Query(`SELECT `+libraryItemCols+` FROM library_items
		WHERE status NOT IN ('declined', 'unpublished') AND (? = '' OR kind = ?)
		ORDER BY status = 'proposed' DESC, name COLLATE NOCASE, id`, kind, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LibraryItem{}
	for rows.Next() {
		it, err := scanLibraryItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// SetLibraryStatus changes the state; published_at is set only on the first published.
func (s *Store) SetLibraryStatus(id int64, status string) error {
	return mustAffect(s.db.Exec(`UPDATE library_items SET status = ?,
		published_at = CASE WHEN ? = 'published' AND published_at IS NULL THEN ? ELSE published_at END
		WHERE id = ?`, status, status, now(), id))
}

// AddLibraryVersion inserts a version. ErrConflict if the version already exists.
func (s *Store) AddLibraryVersion(v *LibraryVersion) error {
	created := now()
	res, err := s.db.Exec(`INSERT INTO library_versions (item_id, version, dir, files, lines, note, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, v.ItemID, v.Version, v.Dir, v.Files, v.Lines, v.Note, created)
	if isUnique(err) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	v.ID, _ = res.LastInsertId()
	v.CreatedAt = parseTime(created)
	return nil
}

// ListLibraryVersions: newest first.
func (s *Store) ListLibraryVersions(itemID int64) ([]LibraryVersion, error) {
	rows, err := s.db.Query(`SELECT id, item_id, version, dir, files, lines, note, created_at
		FROM library_versions WHERE item_id = ? ORDER BY id DESC`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LibraryVersion{}
	for rows.Next() {
		var v LibraryVersion
		var created string
		if err := rows.Scan(&v.ID, &v.ItemID, &v.Version, &v.Dir, &v.Files, &v.Lines, &v.Note, &created); err != nil {
			return nil, err
		}
		v.CreatedAt = parseTime(created)
		out = append(out, v)
	}
	return out, rows.Err()
}

// Install pins an item in a project on a version (used at Publish, for the source project). A new row is
// turned on; an existing one only changes its version (an item turned off in the project stays off). On a
// default item it does nothing: the project already has it on the latest version, and an off switch must be kept.
func (s *Store) Install(projectID, itemID, versionID int64) error {
	def, err := s.IsActiveDefault(itemID)
	if err != nil || def {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO library_installs (project_id, item_id, version_id, enabled) VALUES (?, ?, ?, 1)
		ON CONFLICT (project_id, item_id) DO UPDATE SET version_id = excluded.version_id`,
		projectID, itemID, versionID)
	return err
}

// InstallWithSecrets installs (and enables) the item in the project and saves the secrets, in a single
// transaction: on error neither the install nor any secret remains. An empty value keeps the existing secret.
// On a default item, the "install" deletes the project's row (an off switch, usually): the project follows the default,
// so the latest version; versionID is ignored.
func (s *Store) InstallWithSecrets(projectID, itemID, versionID int64, secrets map[string]string) error {
	def, err := s.IsActiveDefault(itemID)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if def {
		if _, err := tx.Exec(`DELETE FROM library_installs WHERE project_id = ? AND item_id = ?`, projectID, itemID); err != nil {
			return err
		}
	} else if _, err := tx.Exec(`INSERT INTO library_installs (project_id, item_id, version_id, enabled) VALUES (?, ?, ?, 1)
		ON CONFLICT (project_id, item_id) DO UPDATE SET version_id = excluded.version_id, enabled = 1`,
		projectID, itemID, versionID); err != nil {
		return err
	}
	for name, val := range secrets {
		if val == "" {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO library_secrets (project_id, item_id, name, value) VALUES (?, ?, ?, ?)
			ON CONFLICT (project_id, item_id, name) DO UPDATE SET value = excluded.value`, projectID, itemID, name, val); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Uninstall removes the item from the project. ErrNotFound if it was not installed.
func (s *Store) Uninstall(projectID, itemID int64) error {
	return mustAffect(s.db.Exec(`DELETE FROM library_installs WHERE project_id = ? AND item_id = ?`, projectID, itemID))
}

// ListInstalls returns a project's installs.
func (s *Store) ListInstalls(projectID int64) ([]LibraryInstall, error) {
	rows, err := s.db.Query(`SELECT project_id, item_id, version_id, enabled FROM library_installs
		WHERE project_id = ? ORDER BY item_id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LibraryInstall{}
	for rows.Next() {
		var in LibraryInstall
		if err := rows.Scan(&in.ProjectID, &in.ItemID, &in.VersionID, &in.Enabled); err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

// SetSecret saves (or changes) the value of an item's secret in the project.
func (s *Store) SetSecret(projectID, itemID int64, name, value string) error {
	_, err := s.db.Exec(`INSERT INTO library_secrets (project_id, item_id, name, value) VALUES (?, ?, ?, ?)
		ON CONFLICT (project_id, item_id, name) DO UPDATE SET value = excluded.value`, projectID, itemID, name, value)
	return err
}

// Secrets returns the item's secrets in the project (empty map if it has none).
func (s *Store) Secrets(projectID, itemID int64) (map[string]string, error) {
	rows, err := s.db.Query(`SELECT name, value FROM library_secrets WHERE project_id = ? AND item_id = ?`, projectID, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// CountOpenProposals: the pending proposals made from the project.
func (s *Store) CountOpenProposals(projectID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM library_items WHERE status = 'proposed' AND source_project_id = ?`, projectID).Scan(&n)
	return n, err
}

// AddLibraryUse records that the agent used the item in the task.
func (s *Store) AddLibraryUse(itemID, taskID, agentID int64) error {
	_, err := s.db.Exec(`INSERT INTO library_uses (item_id, task_id, agent_id, at) VALUES (?, ?, ?, ?)`,
		itemID, nullID(taskID), nullID(agentID), now())
	return err
}

// RecentLibraryUses returns the last n uses (the task number and title, the agent name), newest first.
func (s *Store) RecentLibraryUses(itemID int64, n int) ([]LibraryUse, error) {
	rows, err := s.db.Query(`SELECT t.id, t.number, t.title, COALESCE(a.name, ''), u.at
		FROM library_uses u JOIN tasks t ON t.id = u.task_id LEFT JOIN agents a ON a.id = u.agent_id
		WHERE u.item_id = ? ORDER BY u.at DESC, u.id DESC LIMIT ?`, itemID, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LibraryUse{}
	for rows.Next() {
		var u LibraryUse
		var at string
		if err := rows.Scan(&u.TaskID, &u.Number, &u.Title, &u.Agent, &at); err != nil {
			return nil, err
		}
		u.At = parseTime(at)
		out = append(out, u)
	}
	return out, rows.Err()
}

// DeleteLibraryItem deletes an item (and what hangs off it); used when a proposal fails after it got an id.
func (s *Store) DeleteLibraryItem(id int64) error {
	_, err := s.db.Exec(`DELETE FROM library_items WHERE id = ?`, id)
	return err
}

// SetLibrarySourceProject: the project in which the item was made (a lead's direct install_mcp, set
// after publishing: a user item being created has source 0 until Publish).
func (s *Store) SetLibrarySourceProject(id, projectID int64) error {
	return mustAffect(s.db.Exec(`UPDATE library_items SET source_project_id = ? WHERE id = ?`, projectID, id))
}

// SetLibraryToolNames saves the tools exposed by an MCP server (the result of the probe at Publish).
func (s *Store) SetLibraryToolNames(id int64, names []string) error {
	_, err := s.db.Exec(`UPDATE library_items SET tool_names = ? WHERE id = ?`, jsonList(names), id)
	return err
}

// ListOpenProposals: the pending proposals made from the project (oldest first).
func (s *Store) ListOpenProposals(projectID int64) ([]LibraryItem, error) {
	rows, err := s.db.Query(`SELECT `+libraryItemCols+` FROM library_items
		WHERE status = 'proposed' AND source_project_id = ? ORDER BY id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LibraryItem{}
	for rows.Next() {
		it, err := scanLibraryItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ListItemInstalls: the projects in which the item is installed.
func (s *Store) ListItemInstalls(itemID int64) ([]LibraryInstall, error) {
	rows, err := s.db.Query(`SELECT project_id, item_id, version_id, enabled FROM library_installs
		WHERE item_id = ? ORDER BY project_id`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LibraryInstall{}
	for rows.Next() {
		var in LibraryInstall
		if err := rows.Scan(&in.ProjectID, &in.ItemID, &in.VersionID, &in.Enabled); err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

// InstallCounts: in how many projects each item is installed (item id -> count).
func (s *Store) InstallCounts() (map[int64]int, error) {
	rows, err := s.db.Query(`SELECT item_id, COUNT(*) FROM library_installs GROUP BY item_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}
