package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	KindProjectFile = "project" // a project file, seen by all agents
	KindMessageFile = "message" // a file attached to a message
)

// Attachment is a file uploaded by the user. MessageID is 0 when it is not tied to a message.
type Attachment struct {
	ID        int64     `json:"id"`
	ProjectID int64     `json:"projectId"`
	MessageID int64     `json:"messageId"`
	Kind      string    `json:"kind"`
	Name      string    `json:"name"`   // the cleaned name, as the user gave it
	Stored    string    `json:"stored"` // the name on disk (random prefix + Name)
	Mime      string    `json:"mime"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"createdAt"`
	Source    string    `json:"-"` // the original path, absolute (files attached by agents); "" = only the copy
}

const attachmentCols = `id, project_id, message_id, kind, name, stored, mime, size, created_at, source`

// CleanFileName keeps only the file name (no folders) and replaces
// dangerous characters with "_". It works on Windows paths too. The name is cut to
// at most 200 bytes (the disk limit is 255, and the random prefix adds 17),
// but the short extension is always kept.
func CleanFileName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, `\`, "/"))
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." {
		return "file"
	}
	const maxBytes = 200
	stem, ext := name, filepath.Ext(name)
	if len(ext) <= 16 {
		stem = strings.TrimSuffix(name, ext)
	} else {
		ext = "" // extension too long: it is part of the stem
	}
	// cut the stem in bytes, but on a rune boundary, so UTF-8 stays valid
	for len(stem)+len(ext) > maxBytes {
		_, size := utf8.DecodeLastRuneInString(stem)
		stem = stem[:len(stem)-size]
	}
	if stem == "" {
		stem = "file"
	}
	return stem + ext
}

// StoredName returns the name on disk: 16 random hex characters + "-" + name.
// The prefix avoids collisions between files with the same name.
func StoredName(clean string) string {
	b := make([]byte, 8)
	rand.Read(b) // crypto/rand does not fail in practice
	return hex.EncodeToString(b) + "-" + clean
}

func scanAttachment(sc scanner) (Attachment, error) {
	var a Attachment
	var msg sql.NullInt64
	var created string
	if err := sc.Scan(&a.ID, &a.ProjectID, &msg, &a.Kind, &a.Name, &a.Stored, &a.Mime, &a.Size, &created, &a.Source); err != nil {
		return Attachment{}, err
	}
	a.MessageID = msg.Int64
	a.CreatedAt = parseTime(created)
	return a, nil
}

func (s *Store) AddAttachment(a *Attachment) error {
	ts := now()
	var msg any
	if a.MessageID != 0 {
		msg = a.MessageID
	}
	res, err := s.db.Exec(`INSERT INTO attachments (project_id, message_id, kind, name, stored, size, mime, created_at, source)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, a.ProjectID, msg, a.Kind, a.Name, a.Stored, a.Size, a.Mime, ts, a.Source)
	if err != nil {
		return err
	}
	if a.ID, err = res.LastInsertId(); err != nil {
		return err
	}
	a.CreatedAt = parseTime(ts)
	return nil
}

func (s *Store) GetAttachment(id int64) (Attachment, error) {
	a, err := scanAttachment(s.db.QueryRow(`SELECT `+attachmentCols+` FROM attachments WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return Attachment{}, ErrNotFound
	}
	return a, err
}

// ListProjectFiles returns the project files, in upload order.
func (s *Store) ListProjectFiles(projectID int64) ([]Attachment, error) {
	rows, err := s.db.Query(`SELECT `+attachmentCols+` FROM attachments
		WHERE project_id = ? AND kind = ? ORDER BY id`, projectID, KindProjectFile)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Attachment{}
	for rows.Next() {
		a, err := scanAttachment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) DeleteAttachment(id int64) error {
	return mustAffect(s.db.Exec(`DELETE FROM attachments WHERE id = ?`, id))
}

// LinkAttachments links to the message the "message" attachments that are not
// linked yet. Project files and those already linked stay untouched.
func (s *Store) LinkAttachments(ids []int64, messageID int64) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.Exec(`UPDATE attachments SET message_id = ?
			WHERE id = ? AND kind = ? AND message_id IS NULL`, messageID, id, KindMessageFile); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// attachmentsFor returns the attachments of the given messages, grouped by message_id,
// through a single query.
func (s *Store) attachmentsFor(messageIDs []int64) (map[int64][]Attachment, error) {
	out := map[int64][]Attachment{}
	if len(messageIDs) == 0 {
		return out, nil
	}
	args := make([]any, len(messageIDs))
	for i, id := range messageIDs {
		args[i] = id
	}
	rows, err := s.db.Query(`SELECT `+attachmentCols+` FROM attachments WHERE message_id IN (?`+
		strings.Repeat(",?", len(messageIDs)-1)+`) ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		a, err := scanAttachment(rows)
		if err != nil {
			return nil, err
		}
		out[a.MessageID] = append(out[a.MessageID], a)
	}
	return out, rows.Err()
}
