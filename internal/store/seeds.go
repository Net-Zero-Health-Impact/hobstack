package store

// SeedDone: the one-time startup data named name was already added in this installation.
func (s *Store) SeedDone(name string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM seeds WHERE name = ?`, name).Scan(&n)
	return n > 0, err
}

// MarkSeed records name as done (a second call changes nothing).
func (s *Store) MarkSeed(name string) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO seeds (name, done_at) VALUES (?, ?)`, name, now())
	return err
}
