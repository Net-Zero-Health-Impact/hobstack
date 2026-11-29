package library

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
)

// UserError is an error the user can fix (not a malfunction): the API shows it as 422.
type UserError struct{ Msg string }

func (e UserError) Error() string { return e.Msg }

// Errors reading a file from Library.
var (
	ErrBadPath = errors.New("bad file path")
	ErrTooBig  = errors.New("file is too big to show")
)

// MaxViewBytes: how much is served from an item's file.
const MaxViewBytes = 512 << 10

// TextFile is a file written by the user in the UI.
type TextFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// ProposalDir is the folder of an item's proposal (exists only while it is proposed).
func (l *Lib) ProposalDir(itemID int64) string {
	return filepath.Join(l.Root, "proposals", strconv.FormatInt(itemID, 10))
}

// DiscardProposal deletes the proposal's folder (e.g. when creating an item fails).
func (l *Lib) DiscardProposal(itemID int64) { os.RemoveAll(l.ProposalDir(itemID)) }

// WriteStaged writes the files made by the user into a work folder (.staging-*), with the same limits as
// CopyStaged. Paths go through checkRel and cannot leave the folder; they are written only in the freshly created folder.
// Call AdoptStaged or delete the folder.
func (l *Lib) WriteStaged(kind string, files []TextFile) (staging string, nfiles, lines int, err error) {
	maxFiles, maxBytes := Limits(kind)
	if len(files) > maxFiles {
		return "", 0, 0, UserError{fmt.Sprintf("too many files (max %d)", maxFiles)}
	}
	type item struct {
		rel  string
		data []byte
	}
	var list []item
	seen := map[string]bool{}
	total := int64(0)
	for _, f := range files {
		rel, err := checkRel(f.Path)
		if err != nil {
			return "", 0, 0, UserError{err.Error()}
		}
		if seen[rel] {
			return "", 0, 0, UserError{fmt.Sprintf("duplicate file %q", f.Path)}
		}
		seen[rel] = true
		total += int64(len(f.Content))
		if total > maxBytes {
			return "", 0, 0, UserError{fmt.Sprintf("files are bigger than %d MB in total", maxBytes>>20)}
		}
		list = append(list, item{rel, []byte(f.Content)})
		lines += countLines([]byte(f.Content))
	}
	tmp, err := l.NewStaging()
	if err != nil {
		return "", 0, 0, err
	}
	for _, f := range list {
		dst := filepath.Join(tmp, f.rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err == nil {
			err = os.WriteFile(dst, f.data, 0o644)
		}
		if err != nil {
			os.RemoveAll(tmp)
			return "", 0, 0, err
		}
	}
	return tmp, len(list), lines, nil
}

// FileInfo: a file in an item's folder.
type FileInfo struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// ListFiles returns the regular files from dir (relative, with '/'), sorted; symlinks are ignored.
func ListFiles(dir string) []FileInfo {
	out := []FileInfo{}
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || len(out) >= 200 {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			out = append(out, FileInfo{Name: filepath.ToSlash(rel), Size: fi.Size()})
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ReadFileIn reads a regular file from dir, with the path resolved through os.Root (it does not leave dir even through a symlink).
// ErrBadPath: absolute path, with "..", empty or with '\'. ErrTooBig: over MaxViewBytes. Missing: os.ErrNotExist.
func ReadFileIn(dir, rel string) ([]byte, error) {
	if rel == "" {
		return nil, ErrBadPath
	}
	for _, c := range rel {
		if c == '\\' {
			return nil, ErrBadPath
		}
	}
	clean, err := checkRel(rel)
	if err != nil || clean != filepath.FromSlash(rel) {
		return nil, ErrBadPath // and unclean paths ("a//b", "./a"): the same path is requested in only one way
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	lst, err := root.Lstat(clean)
	if err != nil {
		return nil, err
	}
	if !lst.Mode().IsRegular() {
		return nil, os.ErrNotExist // folder, symlink or special file: as if it did not exist
	}
	f, err := root.OpenFile(clean, os.O_RDONLY|oNonblock, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || !os.SameFile(lst, fi) {
		return nil, os.ErrNotExist
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxViewBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxViewBytes {
		return nil, ErrTooBig
	}
	return data, nil
}
