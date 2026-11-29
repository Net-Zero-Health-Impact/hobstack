// Package codefiles lists the code files of a project folder, for @ in the chat.
// In a git repo .gitignore decides (git ls-files); otherwise the folder is walked and
// dependencies, builds and hidden folders are skipped.
package codefiles

import (
	"bufio"
	"bytes"
	"io/fs"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// MaxFiles: how many files are kept from a folder (a huge monorepo does not block the chat).
var MaxFiles = 20000

// skipDirs: the folders skipped when the folder is not a git repo.
var skipDirs = map[string]bool{
	"node_modules": true, "vendor": true, "dist": true, "build": true, "target": true,
	"__pycache__": true, "bower_components": true, "coverage": true,
}

// List returns the paths of the files in dir (relative, with "/"), at most MaxFiles.
func List(dir string) ([]string, error) {
	if files, ok := gitFiles(dir); ok {
		return files, nil
	}
	return walk(dir)
}

// gitFiles: the tracked and the new non-ignored files; ok=false if dir is not in a git repo.
func gitFiles(dir string) ([]string, bool) {
	if _, err := exec.LookPath("git"); err != nil {
		return nil, false
	}
	cmd := exec.Command("git", "ls-files", "--cached", "--others", "--exclude-standard", "-z")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return nil, false
	}
	// the files tracked but deleted from disk (rm / mv without commit) stay in --cached: we remove them
	seen := map[string]bool{}
	del := exec.Command("git", "ls-files", "--deleted", "-z")
	del.Dir = dir
	if out, err := del.Output(); err == nil {
		for _, f := range bytes.Split(out, []byte{0}) {
			if len(f) > 0 {
				seen[string(f)] = true
			}
		}
	}
	var files []string
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	sc.Split(splitNUL)
	for sc.Scan() && len(files) < MaxFiles {
		f := sc.Text()
		// dependencies that escaped .gitignore (uncommitted node_modules, vendor) do not enter here either
		if f != "" && !seen[f] && !inSkippedDir(f) {
			seen[f] = true
			files = append(files, f)
		}
	}
	return files, true
}

// inSkippedDir: the path goes through a folder in skipDirs.
func inSkippedDir(rel string) bool {
	parts := strings.Split(rel, "/")
	for _, p := range parts[:len(parts)-1] {
		if skipDirs[p] {
			return true
		}
	}
	return false
}

func splitNUL(data []byte, atEOF bool) (int, []byte, error) {
	if i := bytes.IndexByte(data, 0); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

// errFull stops the walk when MaxFiles was reached.
var errFull = fs.ErrClosed

func walk(dir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == dir {
				return err
			}
			return nil // a subfolder without read permission does not break the list
		}
		if d.IsDir() {
			if p != dir && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return nil
		}
		files = append(files, filepath.ToSlash(rel))
		if len(files) >= MaxFiles {
			return errFull
		}
		return nil
	})
	if err == errFull {
		err = nil
	}
	return files, err
}

// Search returns at most limit paths that contain q (case-insensitive). First those whose name
// starts with q, then those whose name contains it, then those matching only on the path; on a tie
// the shorter name, then the path. Empty q: the first limit paths, in alphabetical order.
func Search(files []string, q string, limit int) []string {
	idx := SearchIdx(files, q, limit)
	out := make([]string, len(idx))
	for i, j := range idx {
		out[i] = files[j]
	}
	return out
}

// SearchIdx is Search, but returns the positions in files (for lists combined from several folders).
func SearchIdx(files []string, q string, limit int) []int {
	q = strings.ToLower(strings.TrimSpace(q))
	type hit struct {
		i, tier, name int
	}
	var hits []hit
	for i, f := range files {
		lf := strings.ToLower(f)
		name := path.Base(lf)
		tier := -1
		switch {
		case q == "":
			tier = 0
		case strings.HasPrefix(name, q):
			tier = 0
		case strings.Contains(name, q):
			tier = 1
		case strings.Contains(lf, q):
			tier = 2
		}
		if tier >= 0 {
			hits = append(hits, hit{i, tier, len(name)})
		}
	}
	sort.Slice(hits, func(x, y int) bool {
		a, b := hits[x], hits[y]
		if q != "" {
			if a.tier != b.tier {
				return a.tier < b.tier
			}
			if a.name != b.name {
				return a.name < b.name
			}
		}
		return files[a.i] < files[b.i]
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]int, len(hits))
	for k, h := range hits {
		out[k] = h.i
	}
	return out
}

// Cache keeps the lists per folder for a few seconds: typing after @ does not reread the disk on every letter.
type Cache struct {
	TTL time.Duration
	mu  sync.Mutex
	m   map[string]cached
}

type cached struct {
	at    time.Time
	files []string
}

func NewCache(ttl time.Duration) *Cache { return &Cache{TTL: ttl, m: map[string]cached{}} }

// Files: the list of folder dir, from the cache if fresh.
func (c *Cache) Files(dir string) ([]string, error) {
	c.mu.Lock()
	e, ok := c.m[dir]
	c.mu.Unlock()
	if ok && time.Since(e.at) < c.TTL {
		return e.files, nil
	}
	files, err := List(dir)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.m[dir] = cached{time.Now(), files}
	c.mu.Unlock()
	return files, nil
}

// Invalidate removes the folder from the cache: the next Files rereads it from disk.
func (c *Cache) Invalidate(dir string) {
	c.mu.Lock()
	delete(c.m, dir)
	c.mu.Unlock()
}
