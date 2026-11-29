package store

// Always-loaded skills: agents get in the turn the request to load the skill (the Skill tool) before anything else.
// The global flag (library_items.always_load) applies in all projects that have the skill; a project can
// override it (library_always). No row in library_always = the project follows the global flag.

// SetItemAlwaysLoad changes the item's global flag.
func (s *Store) SetItemAlwaysLoad(itemID int64, on bool) error {
	return mustAffect(s.db.Exec(`UPDATE library_items SET always_load = ? WHERE id = ?`, on, itemID))
}

// SetProjectAlwaysLoad saves the project's choice; nil deletes it (the project follows the global flag).
func (s *Store) SetProjectAlwaysLoad(projectID, itemID int64, on *bool) error {
	if on == nil {
		_, err := s.db.Exec(`DELETE FROM library_always WHERE project_id = ? AND item_id = ?`, projectID, itemID)
		return err
	}
	_, err := s.db.Exec(`INSERT INTO library_always (project_id, item_id, always) VALUES (?, ?, ?)
		ON CONFLICT (project_id, item_id) DO UPDATE SET always = excluded.always`, projectID, itemID, *on)
	return err
}

// AlwaysLoadOverrides: the project's choices, item -> on / off.
func (s *Store) AlwaysLoadOverrides(projectID int64) (map[int64]bool, error) {
	rows, err := s.db.Query(`SELECT item_id, always FROM library_always WHERE project_id = ?`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		var on bool
		if err := rows.Scan(&id, &on); err != nil {
			return nil, err
		}
		out[id] = on
	}
	return out, rows.Err()
}

// AlwaysLoadIn: the skill is always loaded in the project (the project's choice, otherwise the global flag).
func AlwaysLoadIn(it LibraryItem, overrides map[int64]bool) bool {
	if on, ok := overrides[it.ID]; ok {
		return on
	}
	return it.AlwaysLoad
}
