// Package gitsnap finds the files changed by a run in ways other than Edit / Write
// (cat > f, sed -i, scripts, git checkout...). When the run starts, Take records HEAD and
// the already modified files in the agent's folder (with their content); at the end Changes compares
// the current state with the one at start and returns the files that differ, with a diff.
//
// Only folders inside a git repo; files ignored by git are not seen. If another agent works
// in the same folder at the same time, its changes show up here too (git does not know who wrote).
package gitsnap

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	MaxFiles      = 100              // files returned by Changes (the rest are ignored)
	maxFileBytes  = 1 << 20          // over 1 MB: no content kept / no diff
	maxTotalBytes = 32 << 20         // content kept at start, in total
	maxPatchChars = 200000           // like runner: the sum of the line lengths in a patch
	timeout       = 20 * time.Second // for all the git commands of a Take / Changes
)

// Hunk: a diff block (the same fields as runner.Hunk / store.Hunk).
type Hunk struct {
	OldStart, OldLines, NewStart, NewLines int
	Lines                                  []string // with prefix "-", "+" or " "
}

// Change: a file changed during the run.
type Change struct {
	Path      string // relative to the folder, with "/"
	Kind      string // create, edit, delete
	Patch     []Hunk
	Truncated bool // without a complete diff (binary, too large, too long)
	Committed bool // only entered a commit made in the run (it was already modified at start); Patch = the diff from the commit
}

// state: a file at start. hash "" = does not exist.
type state struct {
	hash    string
	content []byte // nil = not kept (too large); only for the already modified files
	kept    bool
}

// Snapshot: the state of the folder when the run started.
type Snapshot struct {
	dir    string
	prefix string // the folder relative to the repo root ("" or "sub/dir/")
	head   string // "" = repo without commits
	dirty  map[string]state
}

// Take records the folder's state; (nil, nil) if the folder is not in a git repo or git is missing.
func Take(dir string) (*Snapshot, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	prefix, err := git(ctx, dir, nil, "rev-parse", "--show-prefix")
	if err != nil {
		return nil, nil // not a repo (or git is missing): no safety net
	}
	s := &Snapshot{dir: dir, prefix: strings.TrimSpace(string(prefix)), dirty: map[string]state{}}
	if out, err := git(ctx, dir, nil, "rev-parse", "-q", "--verify", "HEAD"); err == nil {
		s.head = strings.TrimSpace(string(out))
	}
	paths, err := s.statusPaths(ctx)
	if err != nil {
		return nil, err
	}
	hashes, err := s.hashNow(ctx, paths)
	if err != nil {
		return nil, err
	}
	total := 0
	for _, p := range paths {
		st := state{hash: hashes[p]}
		if st.hash != "" && st.hash != other {
			if b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p))); err == nil && len(b) <= maxFileBytes && total+len(b) <= maxTotalBytes {
				st.content, st.kept = b, true
				total += len(b)
			}
		} else {
			st.kept = true // deleted: the content is empty
		}
		s.dirty[p] = st
	}
	return s, nil
}

// Dir: the folder the snapshot was made for.
func (s *Snapshot) Dir() string { return s.dir }

// Changes: the files that differ from the start (sorted, max MaxFiles). skip: paths (relative, with "/")
// already recorded otherwise (Edit / Write), which are no longer returned.
func (s *Snapshot) Changes(skip map[string]bool) ([]Change, error) {
	if s == nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cand := map[string]bool{}
	for p := range s.dirty {
		cand[p] = true
	}
	now, err := s.statusPaths(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range now {
		cand[p] = true
	}
	// commits made in the run (git commit, checkout, reset): the files between the old HEAD and the new one
	newHead := ""
	committed := map[string]bool{} // the files from the new commits (the new HEAD descends from the old one)
	if head, err := git(ctx, s.dir, nil, "rev-parse", "-q", "--verify", "HEAD"); err == nil && s.head != "" {
		if h := strings.TrimSpace(string(head)); h != s.head {
			out, err := git(ctx, s.dir, nil, "diff", "--name-only", "-z", "--no-renames", s.head, h, "--", ".")
			if err == nil {
				_, notAncestor := git(ctx, s.dir, nil, "merge-base", "--is-ancestor", s.head, h)
				for _, p := range splitZ(out) {
					cand[s.rel(p)] = true
					if notAncestor == nil {
						committed[s.rel(p)] = true
						newHead = h
					}
				}
			}
		}
	}
	var paths []string
	for p := range cand {
		if p != "" && !skip[p] {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)

	nowHash, err := s.hashNow(ctx, paths)
	if err != nil {
		return nil, err
	}
	var undirty []string // the files that were clean at start: their state back then is the one from HEAD
	for _, p := range paths {
		if _, ok := s.dirty[p]; !ok {
			undirty = append(undirty, p)
		}
	}
	headHash, err := s.headBlobs(ctx, undirty)
	if err != nil {
		return nil, err
	}

	tmp, err := os.MkdirTemp("", "hobstack-gitsnap-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	var out []Change
	for _, p := range paths {
		before, ok := s.dirty[p]
		if !ok {
			before = state{hash: headHash[p]}
		}
		after := nowHash[p]
		if before.hash == other || after == other {
			continue
		}
		if before.hash == after {
			// the content did not change in the run, but the file entered a commit made in the run
			// (e.g. a task that only commits someone else's work): the diff from the commit
			if !committed[p] || len(out) == MaxFiles {
				continue
			}
			if c, ok := s.commitChange(ctx, p, newHead); ok {
				out = append(out, c)
			}
			continue
		}
		if len(out) == MaxFiles {
			break
		}
		c := Change{Path: p, Kind: "edit"}
		switch {
		case before.hash == "":
			c.Kind = "create"
		case after == "":
			c.Kind = "delete"
		}
		c.Patch, c.Truncated = s.diff(ctx, tmp, p, before, after)
		out = append(out, c)
	}
	return out, nil
}

// rel: the path relative to the repo root -> the path relative to the folder ("" if outside the folder)
func (s *Snapshot) rel(p string) string {
	if !strings.HasPrefix(p, s.prefix) {
		return ""
	}
	return strings.TrimPrefix(p, s.prefix)
}

// statusPaths: the modified / new / deleted files in the folder, relative to HEAD (without the ignored ones).
func (s *Snapshot) statusPaths(ctx context.Context) ([]string, error) {
	out, err := git(ctx, s.dir, nil, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames", "--", ".")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, e := range splitZ(out) {
		if len(e) < 4 {
			continue
		}
		if p := s.rel(e[3:]); p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// other: the hash set for what exists but is not a regular file (folder, submodule, symlink): not compared.
const other = "-"

// hashNow: the git hash of the files on disk (as a blob, with the repo's filters); "" = missing,
// other = not a regular file.
func (s *Snapshot) hashNow(ctx context.Context, paths []string) (map[string]string, error) {
	res := map[string]string{}
	var exist []string
	for _, p := range paths {
		fi, err := os.Lstat(filepath.Join(s.dir, filepath.FromSlash(p)))
		switch {
		case err != nil:
		case fi.Mode().IsRegular():
			exist = append(exist, p)
		default:
			res[p] = other
		}
	}
	if len(exist) == 0 {
		return res, nil
	}
	// absolute paths: --stdin-paths reads them relative to the repo root, not to the folder
	var in strings.Builder
	for _, p := range exist {
		in.WriteString(filepath.Join(s.dir, filepath.FromSlash(p)) + "\n")
	}
	out, err := git(ctx, s.dir, []byte(in.String()), "hash-object", "--stdin-paths")
	if err != nil {
		return nil, err
	}
	hashes := strings.Fields(string(out))
	if len(hashes) != len(exist) {
		return nil, fmt.Errorf("git hash-object: %d hashes for %d files", len(hashes), len(exist))
	}
	for i, p := range exist {
		res[p] = hashes[i]
	}
	return res, nil
}

// headBlobs: the hash of the files in HEAD at start; missing = "".
func (s *Snapshot) headBlobs(ctx context.Context, paths []string) (map[string]string, error) {
	res := map[string]string{}
	if s.head == "" || len(paths) == 0 {
		return res, nil
	}
	var in bytes.Buffer
	for _, p := range paths {
		in.WriteString(s.head + ":" + s.prefix + p + "\n")
	}
	out, err := git(ctx, s.dir, in.Bytes(), "cat-file", "--batch-check=%(objectname) %(objecttype)")
	if err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for i := 0; sc.Scan() && i < len(paths); i++ {
		if f := strings.Fields(sc.Text()); len(f) == 2 && f[1] == "blob" {
			res[paths[i]] = f[0]
		}
	}
	return res, nil
}

// diff: the patch between the state at start and the current one, via git diff --no-index on two temporary files.
func (s *Snapshot) diff(ctx context.Context, tmp, p string, before state, after string) ([]Hunk, bool) {
	var old []byte
	switch {
	case before.hash == "":
	case before.kept:
		old = before.content
	default:
		b, err := s.blob(ctx, before.hash)
		if err != nil {
			return nil, true
		}
		old = b
	}
	var cur []byte
	if after != "" {
		b, err := os.ReadFile(filepath.Join(s.dir, filepath.FromSlash(p)))
		if err != nil || len(b) > maxFileBytes {
			return nil, true
		}
		cur = b
	}
	if len(old) > maxFileBytes {
		return nil, true
	}
	a, b := filepath.Join(tmp, "a"), filepath.Join(tmp, "b")
	if os.WriteFile(a, old, 0o600) != nil || os.WriteFile(b, cur, 0o600) != nil {
		return nil, true
	}
	out, err := git(ctx, tmp, nil, "diff", "--no-index", "--no-color", "--no-ext-diff", "-U3", "a", "b")
	var exit *exec.ExitError
	if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1) { // 1 = there are differences
		return nil, true
	}
	return parseHunks(out)
}

// commitChange: file p between the HEAD at start and head (the diff the commits in the run brought).
// ok = false when the commits do not change the file.
func (s *Snapshot) commitChange(ctx context.Context, p, head string) (Change, bool) {
	olds, err := s.headBlobs(ctx, []string{p})
	if err != nil {
		return Change{}, false
	}
	news, err := (&Snapshot{dir: s.dir, prefix: s.prefix, head: head}).headBlobs(ctx, []string{p})
	if err != nil || olds[p] == news[p] {
		return Change{}, false
	}
	c := Change{Path: p, Kind: "edit", Committed: true}
	switch {
	case olds[p] == "":
		c.Kind = "create"
	case news[p] == "":
		c.Kind = "delete"
	}
	// the pathspec is relative to the folder (the command's cwd)
	out, err := git(ctx, s.dir, nil, "diff", "--no-color", "--no-ext-diff", "--no-renames", "-U3", s.head, head, "--", p)
	if err != nil {
		c.Truncated = true
		return c, true
	}
	c.Patch, c.Truncated = parseHunks(out)
	return c, true
}

// blob: the content of a blob (for the files that were clean at start); over 1 MB error.
func (s *Snapshot) blob(ctx context.Context, hash string) ([]byte, error) {
	size, err := git(ctx, s.dir, nil, "cat-file", "-s", hash)
	if err != nil {
		return nil, err
	}
	if n, _ := strconv.Atoi(strings.TrimSpace(string(size))); n > maxFileBytes {
		return nil, errors.New("too large")
	}
	return git(ctx, s.dir, nil, "cat-file", "blob", hash)
}

// parseHunks reads the "@@ -a,b +c,d @@" blocks from a unified diff. truncated: binary or over the limit.
func parseHunks(out []byte) ([]Hunk, bool) {
	var hunks []Hunk
	chars := 0
	inHunk := false
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "Binary files ") {
			return nil, true
		}
		if strings.HasPrefix(line, "@@ ") {
			var h Hunk
			if !parseRange(line, &h) {
				return hunks, true
			}
			hunks = append(hunks, h)
			inHunk = true
			continue
		}
		if !inHunk || line == "" {
			continue
		}
		switch line[0] {
		case ' ', '-', '+':
			chars += len(line)
			if chars > maxPatchChars {
				return hunks, true
			}
			h := &hunks[len(hunks)-1]
			h.Lines = append(h.Lines, line)
		}
		// "\ No newline at end of file" is ignored
	}
	return hunks, false
}

// parseRange: "@@ -1,3 +1,4 @@ ..." -> OldStart, OldLines, NewStart, NewLines (no number = 1)
func parseRange(line string, h *Hunk) bool {
	f := strings.Fields(line)
	if len(f) < 3 || !strings.HasPrefix(f[1], "-") || !strings.HasPrefix(f[2], "+") {
		return false
	}
	var ok1, ok2 bool
	h.OldStart, h.OldLines, ok1 = rangeOf(f[1][1:])
	h.NewStart, h.NewLines, ok2 = rangeOf(f[2][1:])
	return ok1 && ok2
}

func rangeOf(s string) (int, int, bool) {
	start, count, found := strings.Cut(s, ",")
	a, err := strconv.Atoi(start)
	if err != nil {
		return 0, 0, false
	}
	if !found {
		return a, 1, true
	}
	b, err := strconv.Atoi(count)
	return a, b, err == nil
}

func splitZ(b []byte) []string {
	var out []string
	for _, e := range strings.Split(string(b), "\x00") {
		if e != "" {
			out = append(out, e)
		}
	}
	return out
}

// git runs a git command in dir. GIT_OPTIONAL_LOCKS=0: status does not take index.lock, so it does not
// collide with the git of the agent running at the same time.
func git(ctx context.Context, dir string, stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.quotepath=off"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			// the caller decides (git diff --no-index exits with 1 on differences); ExitError keeps the code
			exit.Stderr = stderr.Bytes()
			return out, fmt.Errorf("git %s: %w: %s", args[0], exit, strings.TrimSpace(stderr.String()))
		}
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return out, nil
}
