package store

// ListTaskRunMessages returns the agents' messages (kind msg, not the user's) from
// a task's runs, chronologically; always non-nil.
func (s *Store) ListTaskRunMessages(taskID int64) ([]Message, error) {
	return s.queryMessages(`kind = ? AND author != ? AND run_id IN (SELECT id FROM runs WHERE task_id = ?)`,
		KindMsg, AuthorUser, taskID)
}
