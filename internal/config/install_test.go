package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMoveToInstall(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(t.TempDir(), "HobStack", "data")
	old := filepath.Join(home, ".hobstack")

	// without old data: nothing
	if moved, err := MoveToInstall(home, root); moved != "" || err != nil {
		t.Fatalf("nothing to move: %q %v", moved, err)
	}

	os.MkdirAll(filepath.Join(old, "projects"), 0o755)
	os.WriteFile(filepath.Join(old, "hobstack.db"), []byte("db"), 0o644)
	os.MkdirAll(root, 0o755) // an empty data folder
	moved, err := MoveToInstall(home, root)
	if err != nil || moved != old {
		t.Fatalf("move: %q %v", moved, err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "hobstack.db")); string(b) != "db" {
		t.Fatal("the database did not move")
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("the old folder is still there")
	}

	// the second time: the install already has its database
	os.MkdirAll(old, 0o755)
	os.WriteFile(filepath.Join(old, "hobstack.db"), []byte("other"), 0o644)
	if moved, err := MoveToInstall(home, root); moved != "" || err != nil {
		t.Fatalf("second time: %q %v", moved, err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "hobstack.db")); string(b) != "db" {
		t.Fatal("the install database was replaced")
	}
}
