package store

// The default items in Library: on in all projects, on the latest version, as long as they are published.
// A project turns them off with a library_installs row with enabled = 0. The global keys (library_default_secrets)
// are the fallback for any project that has the item and has no value of its own.

// SetLibraryDefault turns the flag on / off. When turning on, the item's enabled rows are deleted (their projects
// move to default, so to the latest version); the off rows stay and become switch-offs.
func (s *Store) SetLibraryDefault(itemID int64, on bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := mustAffect(tx.Exec(`UPDATE library_items SET is_default = ? WHERE id = ?`, on, itemID)); err != nil {
		return err
	}
	if on {
		if _, err := tx.Exec(`DELETE FROM library_installs WHERE item_id = ? AND enabled = 1`, itemID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetDefaultSecret saves the item's global key; an empty value deletes it.
func (s *Store) SetDefaultSecret(itemID int64, name, value string) error {
	if value == "" {
		_, err := s.db.Exec(`DELETE FROM library_default_secrets WHERE item_id = ? AND name = ?`, itemID, name)
		return err
	}
	_, err := s.db.Exec(`INSERT INTO library_default_secrets (item_id, name, value) VALUES (?, ?, ?)
		ON CONFLICT (item_id, name) DO UPDATE SET value = excluded.value`, itemID, name, value)
	return err
}

// DefaultSecrets returns the item's global keys (an empty map if it has none).
func (s *Store) DefaultSecrets(itemID int64) (map[string]string, error) {
	rows, err := s.db.Query(`SELECT name, value FROM library_default_secrets WHERE item_id = ?`, itemID)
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

// DefaultOffCount: in how many projects the item is off (rows with enabled = 0).
func (s *Store) DefaultOffCount(itemID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM library_installs WHERE item_id = ? AND enabled = 0`, itemID).Scan(&n)
	return n, err
}

// IsActiveDefault: the item is default and published (only then it applies in projects).
func (s *Store) IsActiveDefault(itemID int64) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM library_items WHERE id = ? AND is_default = 1 AND status = ?`,
		itemID, ItemPublished).Scan(&n)
	return n > 0, err
}

// DisableInstall turns the item off in the project (the row with enabled = 0; the version only fills the column).
func (s *Store) DisableInstall(projectID, itemID, versionID int64) error {
	_, err := s.db.Exec(`INSERT INTO library_installs (project_id, item_id, version_id, enabled) VALUES (?, ?, ?, 0)
		ON CONFLICT (project_id, item_id) DO UPDATE SET enabled = 0`, projectID, itemID, versionID)
	return err
}

// EffectiveInstalls: what the project actually has. Its rows (like ListInstalls) plus, for each item
// that is default and published without a row in the project, an install on the newest version (FromDefault). A default
// without any version is skipped. Ordered by item_id.
func (s *Store) EffectiveInstalls(projectID int64) ([]LibraryInstall, error) {
	rows, err := s.db.Query(`
		SELECT project_id, item_id, version_id, enabled, 0 FROM library_installs WHERE project_id = ?
		UNION ALL
		SELECT ?, i.id, (SELECT MAX(v.id) FROM library_versions v WHERE v.item_id = i.id), 1, 1
		FROM library_items i
		WHERE i.is_default = 1 AND i.status = ?
		  AND EXISTS (SELECT 1 FROM library_versions v WHERE v.item_id = i.id)
		  AND NOT EXISTS (SELECT 1 FROM library_installs l WHERE l.project_id = ? AND l.item_id = i.id)
		ORDER BY 2`, projectID, projectID, ItemPublished, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LibraryInstall{}
	for rows.Next() {
		var in LibraryInstall
		if err := rows.Scan(&in.ProjectID, &in.ItemID, &in.VersionID, &in.Enabled, &in.FromDefault); err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

// EffectiveSecrets: the item's global keys, overridden by the project's non-empty values.
func (s *Store) EffectiveSecrets(projectID, itemID int64) (map[string]string, error) {
	out, err := s.DefaultSecrets(itemID)
	if err != nil {
		return nil, err
	}
	own, err := s.Secrets(projectID, itemID)
	if err != nil {
		return nil, err
	}
	for k, v := range own {
		if v != "" {
			out[k] = v
		}
	}
	return out, nil
}
