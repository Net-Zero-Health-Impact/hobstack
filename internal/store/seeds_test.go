package store

import "testing"

func TestSeeds(t *testing.T) {
	s := newStore(t)
	if done, err := s.SeedDone("x"); err != nil || done {
		t.Fatalf("new: done=%v err=%v", done, err)
	}
	for range 2 {
		if err := s.MarkSeed("x"); err != nil {
			t.Fatal(err)
		}
	}
	if done, _ := s.SeedDone("x"); !done {
		t.Fatal("x not done")
	}
	if done, _ := s.SeedDone("y"); done {
		t.Fatal("y done")
	}
}
