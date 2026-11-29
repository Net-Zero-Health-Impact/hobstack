// Package taskfiles copies the files handed over by agents on a task (report_done files).
// The copy is made by hobstack, so we check that the file is in one of the project's folders:
// otherwise an agent could "hand over" any file on the machine, and the UI would serve it.
package taskfiles

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"hobstack/internal/store"
)

// MaxSize: how large a handed-over file can be (as for upload).
const MaxSize = 50 << 20

// Copied describes the copy that was made.
type Copied struct {
	Path   string // the path to display: relative to home when inside it, otherwise absolute
	Name   string
	Stored string // the name of the copy in destDir
	Mime   string
	Size   int64
	Source string // the original path, absolute (for "Show in Finder")
}

var (
	errOutside    = errors.New("outside the project folders; put deliverables in your folder")
	errNotFound   = errors.New("not found")
	errNotRegular = errors.New("not a regular file")
	errTooLarge   = errors.New("larger than 50 MB")
	errEmpty      = errors.New("empty path")
)

// Copy copies the file raw (relative to home or absolute) into destDir.
// roots are the project's folders; the file must be under one of them.
func Copy(roots []string, home, raw, destDir string) (Copied, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsRune(raw, 0) {
		return Copied{}, errEmpty
	}
	abs := raw
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(home, raw)
	}
	abs = filepath.Clean(abs)
	root, rel, ok := within(roots, abs)
	if !ok {
		// the folder may be saved through a symlink (/var -> /private/var on macOS), and the agent
		// hands over the real path (or vice versa): we compare the resolved paths. Opening stays through os.Root
		// on the resolved root, so a symlink pointing outside is still refused.
		root, rel, ok = within(resolveAll(roots), resolveParent(abs))
		if !ok {
			return Copied{}, errOutside
		}
	}
	display := abs
	if r, ok := relTo(home, abs); ok {
		display = r
	} else if r, ok := relTo(resolve(home), resolveParent(abs)); ok {
		display = r
	}

	// through os.Root: ".." and symlinks that leave the root are refused by Go
	r, err := os.OpenRoot(root)
	if err != nil {
		return Copied{}, errNotFound
	}
	defer r.Close()
	lst, err := r.Lstat(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Copied{}, errNotFound
		}
		return Copied{}, errOutside // e.g. a component is a symlink pointing outside
	}
	if !lst.Mode().IsRegular() {
		return Copied{}, errNotRegular // folder, symlink, FIFO, device
	}
	if lst.Size() > MaxSize {
		return Copied{}, errTooLarge
	}
	src, err := r.OpenFile(rel, os.O_RDONLY|oNonblock, 0)
	if err != nil {
		return Copied{}, errOutside
	}
	defer src.Close()

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return Copied{}, err
	}
	name := store.CleanFileName(filepath.Base(abs))
	stored := randomPrefix() + "-" + name
	dst, err := os.OpenFile(filepath.Join(destDir, stored), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return Copied{}, err
	}
	// the file may grow between Lstat and reading: we copy at most MaxSize+1 bytes
	head := make([]byte, 512)
	n, _ := io.ReadFull(src, head)
	head = head[:n]
	size, err := io.Copy(dst, io.MultiReader(bytes.NewReader(head), io.LimitReader(src, MaxSize+1-int64(n))))
	cerr := dst.Close()
	if err == nil {
		err = cerr
	}
	if err == nil && size > MaxSize {
		err = errTooLarge
	}
	if err != nil {
		os.Remove(filepath.Join(destDir, stored))
		return Copied{}, err
	}
	return Copied{Path: display, Name: name, Stored: stored, Mime: detectMime(name, head), Size: size, Source: abs}, nil
}

// Save writes a file uploaded by the user into destDir, with a random prefix (as in Copy).
// name must already be cleaned (store.CleanFileName); Path stays the name.
func Save(src io.Reader, name, destDir string) (Copied, error) {
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return Copied{}, err
	}
	stored := randomPrefix() + "-" + name
	path := filepath.Join(destDir, stored)
	dst, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return Copied{}, err
	}
	head := make([]byte, 512)
	n, _ := io.ReadFull(src, head)
	head = head[:n]
	size, err := io.Copy(dst, io.MultiReader(bytes.NewReader(head), io.LimitReader(src, MaxSize+1-int64(n))))
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err == nil && size > MaxSize {
		err = errTooLarge
	}
	if err != nil {
		os.Remove(path)
		return Copied{}, err
	}
	return Copied{Path: name, Name: name, Stored: stored, Mime: detectMime(name, head), Size: size}, nil
}

// within looks for the root that contains abs and returns the path relative to it.
func within(roots []string, abs string) (root, rel string, ok bool) {
	for _, r := range roots {
		if rel, ok := relTo(r, abs); ok {
			return filepath.Clean(r), rel, true
		}
	}
	return "", "", false
}

// RelIn: p (absolute) relative to dir, only if strictly under it; also compares the resolved paths (symlinks).
func RelIn(dir, p string) (string, bool) {
	if !filepath.IsAbs(p) {
		return "", false
	}
	if rel, ok := relTo(dir, p); ok {
		return rel, true
	}
	return relTo(resolve(dir), resolveParent(p))
}

// resolve: the path without symlinks (the same path if it cannot be resolved, e.g. deleted folder).
func resolve(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// resolveParent resolves only the folder: a symlink in place of the file stays a symlink
// (and is refused later as "not a regular file").
func resolveParent(p string) string {
	return filepath.Join(resolve(filepath.Dir(p)), filepath.Base(p))
}

func resolveAll(roots []string) []string {
	out := make([]string, len(roots))
	for i, r := range roots {
		out[i] = resolve(r)
	}
	return out
}

// relTo: abs relative to dir, only if strictly under dir.
func relTo(dir, abs string) (string, bool) {
	if dir == "" {
		return "", false
	}
	rel, err := filepath.Rel(filepath.Clean(dir), abs)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return rel, true
}

func detectMime(name string, head []byte) string {
	if m := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); m != "" {
		return m
	}
	return http.DetectContentType(head)
}

// randomPrefix: 16 hex characters, so two handovers of the same file do not overwrite each other.
func randomPrefix() string {
	b := make([]byte, 8)
	rand.Read(b) // crypto/rand.Read does not fail (Go 1.24+)
	return hex.EncodeToString(b)
}
