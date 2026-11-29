package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// legacyName is the app's old name (foreman): the data was in ~/.foreman/foreman.db.
const legacyName = "foreman"

// MoveLegacyData moves ~/.foreman to ~/.<AppName> once and renames the database
// (with -wal / -shm). A symlink to the new one stays in place of the old folder, so the old texts
// (tasks, messages, instructions) that contain the old path keep working.
// Returns the old folder if it moved something, otherwise "". It touches nothing if the new folder exists.
// Called at startup, before the database is opened.
func MoveLegacyData(home string) (string, error) {
	oldRoot := filepath.Join(home, "."+legacyName)
	newRoot := filepath.Join(home, "."+AppName)
	if _, err := os.Lstat(newRoot); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	fi, err := os.Lstat(oldRoot)
	if err != nil || !fi.IsDir() {
		return "", nil // no old data (or it is already a symlink)
	}
	if err := os.Rename(oldRoot, newRoot); err != nil {
		return "", err
	}
	for _, suffix := range []string{".db", ".db-wal", ".db-shm"} {
		from := filepath.Join(newRoot, legacyName+suffix)
		if _, err := os.Stat(from); err != nil {
			continue
		}
		if err := os.Rename(from, filepath.Join(newRoot, AppName+suffix)); err != nil {
			return oldRoot, err
		}
	}
	// on Windows the symlink needs special rights: without it, the old path simply no longer exists
	_ = os.Symlink(newRoot, oldRoot)
	return oldRoot, nil
}

// MoveToInstall moves the data once from ~/.hobstack to the installer's folder (root = <folder>/data),
// when there is no database there yet. Returns the old folder if it moved something. On error (e.g. an old HobStack
// holds the database open) it changes nothing: the caller stays on the old folder.
func MoveToInstall(home, root string) (string, error) {
	oldRoot := filepath.Join(home, "."+AppName)
	if filepath.Clean(oldRoot) == filepath.Clean(root) {
		return "", nil
	}
	if _, err := os.Stat(filepath.Join(root, AppName+".db")); err == nil {
		return "", nil // the install already has its data
	}
	fi, err := os.Lstat(oldRoot)
	if err != nil || !fi.IsDir() {
		return "", nil // nothing to move
	}
	if _, err := os.Stat(filepath.Join(oldRoot, AppName+".db")); err != nil {
		return "", nil
	}
	// an empty data folder (created by an earlier start) must not block the move
	if entries, err := os.ReadDir(root); err == nil {
		if len(entries) > 0 {
			return "", errors.New(root + " already has files; leaving the data in " + oldRoot)
		}
		os.Remove(root)
	}
	if err := os.MkdirAll(filepath.Dir(root), 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(oldRoot, root); err != nil {
		return "", err
	}
	return oldRoot, nil
}
