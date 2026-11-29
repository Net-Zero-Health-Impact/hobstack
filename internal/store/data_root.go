package store

// the text columns that the agents keep using (instructions, briefs, schedules)
// and the path of the modified files (Modified / View file); the history (messages, events) stays
// as it was written, the old path works there through the symlink set by config.MoveLegacyData
var dataRootColumns = []struct{ table, column string }{
	{"agents", "background"}, {"agents", "instructions"}, {"agents", "responsibilities"}, {"agents", "done_def"},
	{"projects", "goal"}, {"projects", "context"}, {"project_folders", "context"},
	{"tasks", "description"}, {"tasks", "feedback"},
	{"recurring_tasks", "description"},
	{"task_changes", "path"},
}

// RewriteDataRoot replaces the old data folder with the new one (old + "/" -> new + "/", and with "\"
// on Windows) in the columns above, in one transaction. Called once, after the data move.
func (s *Store) RewriteDataRoot(old, new string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, sep := range []string{"/", `\`} {
		from, to := old+sep, new+sep
		for _, c := range dataRootColumns {
			// table and column names are constants from the code, not user input
			q := `UPDATE ` + c.table + ` SET ` + c.column + ` = replace(` + c.column + `, ?, ?) WHERE instr(` + c.column + `, ?) > 0`
			if _, err := tx.Exec(q, from, to, from); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
