// Package library holds the reusable items (tools, skills, MCP servers):
// copies agent proposals, publishes read-only versions and builds
// each project's Claude Code plugin.
package library

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"hobstack/internal/store"
)

// Limits: how many files and how many bytes (in total) an item of the given kind may have.
// A skill can have many files (references, examples); tools and MCP servers stay small.
func Limits(kind string) (files int, bytes int64) {
	if kind == store.KindSkill {
		return 200, 10 << 20
	}
	return 20, 1 << 20
}

// Lib works on disk in Root (~/.hobstack/library) and in the store.
type Lib struct {
	Root string
	St   *store.Store

	// ProxyURL gives the local proxy address for an OAuth server in a project (set in main to the mcpauth
	// manager's ProxyURL). nil = OAuth servers count as not connected.
	ProxyURL func(projectID int64, name string) string

	mu       sync.Mutex            // protects the map below
	buildMus map[int64]*sync.Mutex // one build per project
	itemMus  map[int64]*sync.Mutex // one publish per item

	keyMu sync.Mutex
	key   []byte // HMAC key for the build hashes (Root/.hashkey), read on first use
}

func New(root string, st *store.Store) *Lib {
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	l := &Lib{Root: root, St: st, buildMus: map[int64]*sync.Mutex{}, itemMus: map[int64]*sync.Mutex{}}
	l.sweepRunFiles()
	l.sweepStaging()
	return l
}

// RunDir is the folder of the runs' --mcp-config files (0700): they hold secrets.
func (l *Lib) RunDir() string { return filepath.Join(l.Root, "run") }

// WriteMCPConfig writes a run's MCP configuration to a 0600 file and returns the path.
// Secrets must not appear on the command line (visible with ps).
func (l *Lib) WriteMCPConfig(runID, cfg string) (string, error) {
	dir := l.RunDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, runID+".mcp.json")
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		return "", err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}

// RemoveMCPConfig deletes a run's file (called when the run ends).
func (l *Lib) RemoveMCPConfig(runID string) {
	os.Remove(filepath.Join(l.RunDir(), runID+".mcp.json"))
}

// sweepRunFiles deletes ALL files in run/ at startup: no run from before the restart can use them anymore.
func (l *Lib) sweepRunFiles() {
	entries, err := os.ReadDir(l.RunDir())
	if err != nil {
		return
	}
	for _, e := range entries {
		os.RemoveAll(filepath.Join(l.RunDir(), e.Name()))
	}
}

// safeName: item names end up in paths on disk, so no separators or "..".
// Same rule as the global names (no '.' or '_').
var safeName = regexp.MustCompile(`^[a-z][a-z0-9-]{1,39}$`)

// envName: a secret's name becomes the environment variable.
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// CopyProposal copies the files from the agent's folder into Root/proposals/<item-id>/.
// Every path must be relative and stay inside srcDir: no "..", no absolute paths,
// no symlinks (not along the way either), no folders, within the kind's limits (see Limits).
func (l *Lib) CopyProposal(itemID int64, srcDir string, files []string) (dir string, nfiles, lines int, err error) {
	kind := store.KindTool // the kind decides the limits; a missing item gets the strict limits
	if it, err := l.St.GetLibraryItem(itemID); err == nil {
		kind = it.Kind
	}
	staging, nfiles, lines, err := l.CopyStaged(kind, srcDir, files)
	if err != nil {
		return "", 0, 0, err
	}
	defer os.RemoveAll(staging) // after the rename it no longer exists
	dir = filepath.Join(l.Root, "proposals", strconv.FormatInt(itemID, 10))
	if err := os.RemoveAll(dir); err != nil {
		return "", 0, 0, err
	}
	if err := os.Rename(staging, dir); err != nil {
		return "", 0, 0, err
	}
	return dir, nfiles, lines, nil
}

// AdoptStaged moves a folder from CopyStaged to the item's proposal location (replacing an orphan folder).
func (l *Lib) AdoptStaged(staging string, itemID int64) (string, error) {
	dir := filepath.Join(l.Root, "proposals", strconv.FormatInt(itemID, 10))
	// ids can be reused after a delete (no AUTOINCREMENT): an old folder with this id is an orphan
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.Rename(staging, dir); err != nil {
		return "", err
	}
	return dir, nil
}

// NewStaging creates an empty working folder (Root/proposals/.staging-*), for proposals without files.
func (l *Lib) NewStaging() (string, error) {
	base := filepath.Join(l.Root, "proposals")
	if err := os.MkdirAll(base, 0o755); err != nil {
		return "", err
	}
	return os.MkdirTemp(base, ".staging-")
}

// sweepStaging deletes the .staging-* folders left over for more than 24h (crash).
func (l *Lib) sweepStaging() {
	base := filepath.Join(l.Root, "proposals")
	entries, _ := os.ReadDir(base)
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && strings.HasPrefix(e.Name(), ".staging-") && time.Since(fi.ModTime()) > 24*time.Hour {
			os.RemoveAll(filepath.Join(base, e.Name()))
		}
	}
}

// CopyStaged does the same checks as CopyProposal, but writes into a working folder (.staging-*),
// with no item in the database. Call AdoptStaged to make it an item's proposal, or delete it.
func (l *Lib) CopyStaged(kind, srcDir string, files []string) (staging string, nfiles, lines int, err error) {
	if len(files) == 0 {
		return "", 0, 0, errors.New("no files to copy")
	}
	maxFiles, maxBytes := Limits(kind)
	if len(files) > maxFiles {
		return "", 0, 0, fmt.Errorf("too many files (max %d)", maxFiles)
	}
	// srcDir is resolved once; everything we read must stay under it
	base, err := filepath.EvalSymlinks(srcDir)
	if err != nil {
		return "", 0, 0, fmt.Errorf("source folder: %w", err)
	}
	root, err := os.OpenRoot(base) // opens through root cannot escape base, not even through a symlink swapped in the meantime
	if err != nil {
		return "", 0, 0, fmt.Errorf("source folder: %w", err)
	}
	defer root.Close()
	type file struct {
		rel  string
		data []byte
		mode fs.FileMode
	}
	var list []file
	seen := map[string]bool{}
	total := int64(0)
	for _, raw := range files {
		rel, err := checkRel(raw)
		if err != nil {
			return "", 0, 0, err
		}
		if seen[rel] {
			return "", 0, 0, fmt.Errorf("duplicate file %q", raw)
		}
		seen[rel] = true
		fi, err := lstatPath(base, rel)
		if err != nil {
			return "", 0, 0, fmt.Errorf("%q: %w", raw, err)
		}
		if hardLinked(fi) {
			return "", 0, 0, fmt.Errorf("%q: hard links are not allowed", raw)
		}
		// the budget is counted on the bytes actually read, not on the size from Lstat
		data, err := readFile(root, rel, fi, maxBytes-total)
		if err != nil {
			return "", 0, 0, fmt.Errorf("%q: %w", raw, err)
		}
		total += int64(len(data))
		mode := fs.FileMode(0o644)
		if fi.Mode()&0o111 != 0 {
			mode = 0o755
		}
		list = append(list, file{rel, data, mode})
		lines += countLines(data)
	}

	tmp, err := l.NewStaging()
	if err != nil {
		return "", 0, 0, err
	}
	for _, f := range list {
		dst := filepath.Join(tmp, f.rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			os.RemoveAll(tmp)
			return "", 0, 0, err
		}
		if err := os.WriteFile(dst, f.data, f.mode); err != nil {
			os.RemoveAll(tmp)
			return "", 0, 0, err
		}
		_ = os.Chmod(dst, f.mode) // the umask must not strip the execute bit from us
	}
	return tmp, len(list), lines, nil
}

// checkRel validates a relative path and returns it cleaned.
func checkRel(raw string) (string, error) {
	if raw == "" || strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("bad path %q", raw)
	}
	if filepath.IsAbs(raw) || strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) || filepath.VolumeName(raw) != "" {
		return "", fmt.Errorf("absolute path %q is not allowed", raw)
	}
	rel := filepath.Clean(raw)
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q leaves the folder", raw)
	}
	return rel, nil
}

// lstatPath checks every component of the path (not just the last): no symlinks,
// parents are folders, and the file is regular.
func lstatPath(base, rel string) (fs.FileInfo, error) {
	cur := base
	parts := strings.Split(rel, string(filepath.Separator))
	for i, p := range parts {
		cur = filepath.Join(cur, p)
		fi, err := os.Lstat(cur)
		if err != nil {
			return nil, err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return nil, errors.New("symlinks are not allowed")
		}
		if i < len(parts)-1 {
			if !fi.IsDir() {
				return nil, errors.New("parent is not a folder")
			}
			continue
		}
		if !fi.Mode().IsRegular() {
			return nil, errors.New("not a regular file")
		}
		return fi, nil
	}
	return nil, errors.New("empty path")
}

// readFile opens the file through root, requires it to be the same file seen by Lstat and reads it
// at most budget bytes (one extra, so we know it was exceeded).
func readFile(root *os.Root, rel string, lst fs.FileInfo, budget int64) ([]byte, error) {
	// O_NONBLOCK: a FIFO put in place of the file does not block us at open
	f, err := root.OpenFile(rel, os.O_RDONLY|oNonblock, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || !os.SameFile(lst, fi) || hardLinked(fi) {
		return nil, errors.New("file changed or is not a plain file")
	}
	data, err := io.ReadAll(io.LimitReader(f, budget+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > budget {
		return nil, errors.New("files are bigger than the size limit in total")
	}
	return data, nil
}

func countLines(data []byte) int {
	n := bytes.Count(data, []byte("\n"))
	if len(data) > 0 && data[len(data)-1] != '\n' {
		n++
	}
	return n
}

// Publish turns the proposal (on top of the current version, if there is one) into a read-only version,
// marks it published and installs it in the source project.
func (l *Lib) Publish(itemID int64, note string) (store.LibraryVersion, error) {
	return l.publish(itemID, note, false, false, false)
}

// PublishSkipTest is like Publish, but without the local MCP server test (ToolNames stays empty). For items
// made by the user and for "Publish without test", after the command is confirmed.
func (l *Lib) PublishSkipTest(itemID int64, note string) (store.LibraryVersion, error) {
	return l.publish(itemID, note, false, true, false)
}

// PublishReplace is like PublishSkipTest, but the new version has only the proposal's files: those from the
// previous version are no longer copied underneath. For a skill's Update from its source (files deleted at the
// source disappear from the new version too).
func (l *Lib) PublishReplace(itemID int64, note string) (store.LibraryVersion, error) {
	return l.publish(itemID, note, false, true, true)
}

// probeTimeout: how long we wait for a local MCP server to answer at publish (an `npx` may download the package).
var probeTimeout = 30 * time.Second

// ErrStatus: the item is not in the right state for the action (checked under the item's lock).
var ErrStatus = errors.New("the item is not in a state that allows this")

// KeepInSource ("Keep in <project>"): takes a snapshot of the proposal as a version, installs it in the source project
// and sets the declined state directly. The item is never published (published_at stays NULL), so no other
// project can install it. Only for proposals with a source project.
func (l *Lib) KeepInSource(itemID int64, note string, skipTest bool) (store.LibraryVersion, error) {
	return l.publish(itemID, note, true, skipTest, false)
}

// Decline rejects a proposal completely (without "Keep"): deletes the files and sets the declined state, under the item's lock.
func (l *Lib) Decline(itemID int64) error {
	mu := l.lockFor(l.itemMus, itemID)
	mu.Lock()
	defer mu.Unlock()
	it, err := l.St.GetLibraryItem(itemID)
	if err != nil {
		return err
	}
	if it.Status != store.ItemProposed {
		return ErrStatus
	}
	l.DiscardProposal(itemID)
	return l.St.SetLibraryStatus(itemID, store.ItemDeclined)
}

// replace: the new version does not start from the previous version's files (see PublishReplace).
func (l *Lib) publish(itemID int64, note string, keep, skipTest, replace bool) (store.LibraryVersion, error) {
	// one publish per item: otherwise two calls would pick the same version
	mu := l.lockFor(l.itemMus, itemID)
	mu.Lock()
	defer mu.Unlock()
	return l.publishLocked(itemID, note, keep, skipTest, replace)
}

// PublishReplaceStaged: Update of a published skill from its source. Under the item's lock it moves the working folder
// (from CopyStaged) to the proposal location and publishes with PublishReplace: two concurrent updates do not mix
// their files and do not take each other's proposal. The item must be published (otherwise ErrStatus, with
// nothing changed). On error the proposal is deleted; the staging stays with the caller.
func (l *Lib) PublishReplaceStaged(itemID int64, staging, note string) (store.LibraryVersion, error) {
	mu := l.lockFor(l.itemMus, itemID)
	mu.Lock()
	defer mu.Unlock()
	it, err := l.St.GetLibraryItem(itemID)
	if err != nil {
		return store.LibraryVersion{}, err
	}
	if it.Status != store.ItemPublished {
		return store.LibraryVersion{}, ErrStatus
	}
	if _, err := l.AdoptStaged(staging, itemID); err != nil {
		return store.LibraryVersion{}, err
	}
	v, err := l.publishLocked(itemID, note, false, true, true)
	if err != nil {
		l.DiscardProposal(itemID)
	}
	return v, err
}

// publishLocked: the body of publish; the caller holds the item's lock.
func (l *Lib) publishLocked(itemID int64, note string, keep, skipTest, replace bool) (store.LibraryVersion, error) {
	it, err := l.St.GetLibraryItem(itemID)
	if err != nil {
		return store.LibraryVersion{}, err
	}
	// the state is checked here, under the lock: between the API check and the lock another action could appear
	if keep && (it.Status != store.ItemProposed || it.SourceProjectID == 0) {
		return store.LibraryVersion{}, ErrStatus
	}
	if !keep && it.Status != store.ItemProposed && it.Status != store.ItemPublished && !(it.Status == store.ItemDeclined && it.SourceProjectID == 0) { // last one: a user's item, hidden while it is being created
		return store.LibraryVersion{}, ErrStatus
	}
	if !safeName.MatchString(it.Name) {
		return store.LibraryVersion{}, fmt.Errorf("bad item name %q", it.Name)
	}
	prop := filepath.Join(l.Root, "proposals", strconv.FormatInt(itemID, 10))
	if fi, err := os.Stat(prop); err != nil || !fi.IsDir() {
		return store.LibraryVersion{}, UserError{"nothing to publish: no proposal files"}
	}
	// a local MCP server is tested here, at the user's action (not at the agent's proposal,
	// which would run a command chosen by the agent outside its permissions). Without secrets.
	// skipTest: the user chose to publish without a test (or made the item themselves)
	if it.Kind == store.KindMCP && it.Transport == "local" && !skipTest {
		args := make([]string, len(it.Args))
		for i, a := range it.Args {
			args[i] = strings.ReplaceAll(a, "${DIR}", prop)
		}
		names, err := ProbeMCPIn(prop, it.Command, args, nil, probeTimeout)
		if err != nil {
			msg := strings.TrimSpace(err.Error())
			if r := []rune(msg); len(r) > 300 {
				msg = string(r[:300]) + "..."
			}
			return store.LibraryVersion{}, UserError{"The server did not answer tools/list: " + msg}
		}
		if err := l.St.SetLibraryToolNames(itemID, names); err != nil {
			return store.LibraryVersion{}, err
		}
	}
	versions, err := l.St.ListLibraryVersions(itemID)
	if err != nil {
		return store.LibraryVersion{}, err
	}
	next := "1.0"
	var prev string
	if len(versions) > 0 {
		next = nextVersion(versions[0].Version)
		prev = versions[0].Dir
	}
	itemDir := filepath.Join(l.Root, "items", strconv.FormatInt(itemID, 10))
	dest := filepath.Join(itemDir, next)
	if err := os.MkdirAll(itemDir, 0o755); err != nil {
		return store.LibraryVersion{}, err
	}
	sweepTmp(itemDir)
	if _, err := os.Lstat(dest); err == nil {
		// next comes from the last row in the database, and we hold the item's lock: a dest without a row in the database is an orphan
		// (crash between rename and AddLibraryVersion). One with a row in the database is not touched.
		for _, v := range versions {
			if v.Dir == dest {
				return store.LibraryVersion{}, fmt.Errorf("version folder %s already exists", dest)
			}
		}
		if err := os.RemoveAll(dest); err != nil {
			return store.LibraryVersion{}, err
		}
	}
	// built in a temporary folder and moved into place only at the end
	tmp, err := os.MkdirTemp(itemDir, next+".tmp-")
	if err != nil {
		return store.LibraryVersion{}, err
	}
	defer os.RemoveAll(tmp) // after the rename it no longer exists
	if prev != "" && dirExists(prev) && !replace {
		if err := copyTree(prev, tmp); err != nil {
			return store.LibraryVersion{}, err
		}
	}
	if err := copyTree(prop, tmp); err != nil {
		return store.LibraryVersion{}, err
	}
	nfiles, lines, err := freeze(tmp)
	if err != nil {
		return store.LibraryVersion{}, err
	}
	if err := os.Rename(tmp, dest); err != nil {
		return store.LibraryVersion{}, err
	}
	v := store.LibraryVersion{ItemID: itemID, Version: next, Dir: dest, Files: nfiles, Lines: lines, Note: note}
	if err := l.St.AddLibraryVersion(&v); err != nil {
		os.RemoveAll(dest) // we just created it ourselves, under the lock
		return store.LibraryVersion{}, err
	}
	if keep {
		// install first, then declined: on an error the item stays proposed (not published)
		if err := l.St.Install(it.SourceProjectID, itemID, v.ID); err != nil {
			return store.LibraryVersion{}, err
		}
		if err := l.St.SetLibraryStatus(itemID, store.ItemDeclined); err != nil {
			return store.LibraryVersion{}, err
		}
		_ = os.RemoveAll(prop)
		return v, nil
	}
	if err := l.St.SetLibraryStatus(itemID, store.ItemPublished); err != nil {
		return store.LibraryVersion{}, err
	}
	if it.SourceProjectID != 0 {
		if err := l.St.Install(it.SourceProjectID, itemID, v.ID); err != nil {
			return store.LibraryVersion{}, err
		}
	}
	_ = os.RemoveAll(prop)
	return v, nil
}

// sweepTmp deletes the temporary publish folders left over for more than 24h (crash).
func sweepTmp(itemDir string) {
	entries, _ := os.ReadDir(itemDir)
	for _, e := range entries {
		if !strings.Contains(e.Name(), ".tmp-") {
			continue
		}
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > 24*time.Hour {
			os.RemoveAll(filepath.Join(itemDir, e.Name()))
		}
	}
}

// nextVersion: "1.0" -> "1.1".
func nextVersion(v string) string {
	major, minor, ok := strings.Cut(v, ".")
	m, err := strconv.Atoi(minor)
	if !ok || err != nil {
		return v + ".1"
	}
	return major + "." + strconv.Itoa(m+1)
}

// copyTree copies the regular files from src to dst (folders created as needed), keeping the execute bit.
// Symlinks and odd files are ignored.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		mode := fs.FileMode(0o644)
		if fi.Mode()&0o111 != 0 {
			mode = 0o755
		}
		if err := os.WriteFile(target, data, mode); err != nil {
			return err
		}
		return os.Chmod(target, mode)
	})
}

// freeze makes the files read-only (0o444, scripts 0o555) and counts the files and lines.
func freeze(dir string) (nfiles, lines int, err error) {
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		mode := fs.FileMode(0o444)
		if fi.Mode()&0o111 != 0 {
			mode = 0o555
		}
		if err := os.Chmod(path, mode); err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		nfiles++
		lines += countLines(data)
		return nil
	})
	return
}

// BuildRoot: the folder with the plugin builds (build/<project>-<hash>/).
func (l *Lib) BuildRoot() string { return filepath.Join(l.Root, "build") }

// Build is what a run receives: the project's plugin and what is added to the command line and to the turn.
type Build struct {
	PluginDir   string           // "" if the project has no skills / tools installed
	MCPServers  map[string]any   // goes into mcpServers in --mcp-config
	Allow       []string         // "mcp__<server>" for the active servers
	TurnLines   []string         // text for the agent (without secret values)
	ToolPaths   map[string]int64 // command path -> item (for "Recent use")
	Skills      []SkillInfo      // skills put in the plugin, sorted by name (the "/" list in chat)
	NeedsSignIn []string         // OAuth servers left out because nobody has signed in to them
}

// SignInLine: the turn's note for an OAuth server that is off until the user signs in.
func SignInLine(name string) string {
	return "Library server " + name + " is off: it needs the user to sign in to it. If you need it, tell the user to connect it (Needs you); otherwise continue without it."
}

// SkillInfo: a skill enabled in the project, as the user sees it in the chat list.
type SkillInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (l *Lib) projectMu(id int64) *sync.Mutex { return l.lockFor(l.buildMus, id) }

func (l *Lib) lockFor(set map[int64]*sync.Mutex, id int64) *sync.Mutex {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := set[id]
	if m == nil {
		m = &sync.Mutex{}
		set[id] = m
	}
	return m
}

// Build rebuilds the project's plugin in Root/build/<id>: writes to a temporary folder and then moves it
// into place, with a per-project mutex so two builds do not trample each other.
func (l *Lib) Build(projectID int64) (Build, error) {
	mu := l.projectMu(projectID)
	mu.Lock()
	defer mu.Unlock()

	out := Build{MCPServers: map[string]any{}, ToolPaths: map[string]int64{}}
	installs, err := l.St.EffectiveInstalls(projectID) // with the default items
	if err != nil {
		return out, err
	}
	buildRoot := filepath.Join(l.Root, "build")
	if err := os.MkdirAll(buildRoot, 0o755); err != nil {
		return out, err
	}
	pid := strconv.FormatInt(projectID, 10)
	hash, err := l.inputsHash(projectID, installs)
	if err != nil {
		return out, err
	}
	// the folder name has the inputs' hash: an identical build reuses it, a different one writes another folder,
	// and a folder that may still be used by a run (--plugin-dir) is never modified or deleted
	final := filepath.Join(buildRoot, pid+"-"+hash)
	// identical hash: the folder already exists, so we copy nothing (we only compute the servers, lines and paths)
	hit := dirExists(final)
	if hit {
		// used again: cleanOld looks at mtime, so a folder reused for days must not look old
		now := time.Now()
		_ = os.Chtimes(final, now, now)
	}
	tmp := ""
	if !hit {
		tmp, err = os.MkdirTemp(buildRoot, pid+".tmp-")
		if err != nil {
			return out, err
		}
		defer os.RemoveAll(tmp) // after the rename it no longer exists
	}

	overrides, err := l.St.AlwaysLoadOverrides(projectID)
	if err != nil {
		return out, err
	}
	var toolLines, always []string
	pluginItems := 0
	for _, in := range installs {
		if !in.Enabled {
			continue
		}
		it, err := l.St.GetLibraryItem(in.ItemID)
		if err != nil {
			log.Printf("library: item %d: %v", in.ItemID, err)
			continue
		}
		ver, ok, err := l.versionOf(it.ID, in.VersionID)
		if err != nil {
			return out, err
		}
		if !ok {
			log.Printf("library: install of item %d points to version %d, which is not one of its versions", it.ID, in.VersionID)
			continue
		}
		if !safeName.MatchString(it.Name) {
			log.Printf("library: skipping item with unsafe name %q", it.Name)
			continue
		}
		secrets, err := l.St.EffectiveSecrets(projectID, it.ID)
		if err != nil {
			return out, err
		}
		switch it.Kind {
		case store.KindSkill:
			if !dirExists(ver.Dir) {
				log.Printf("library: version dir %s is missing, skipping %s", ver.Dir, it.Name)
				continue
			}
			if !hit {
				if err := copyTree(ver.Dir, filepath.Join(tmp, "skills", it.Name)); err != nil {
					return out, err
				}
			}
			pluginItems++
			out.Skills = append(out.Skills, SkillInfo{Name: it.Name, Description: it.Description})
			if store.AlwaysLoadIn(it, overrides) {
				always = append(always, PluginName+":"+it.Name)
			}
		case store.KindTool:
			if !dirExists(ver.Dir) {
				log.Printf("library: version dir %s is missing, skipping %s", ver.Dir, it.Name)
				continue
			}
			line, path, err := l.buildTool(tmp, final, hit, it, ver.Dir, secrets)
			if err != nil {
				return out, err
			}
			if path == "" {
				out.TurnLines = append(out.TurnLines, line)
				continue
			}
			out.ToolPaths[path] = it.ID
			toolLines = append(toolLines, line)
			pluginItems++
		case store.KindMCP:
			if miss := missingSecret(it.Secrets, secrets); miss != "" {
				out.TurnLines = append(out.TurnLines, fmt.Sprintf("Library server %s is off: missing secret %s. Ask the user to add it in the project's Library settings.", it.Name, miss))
				continue
			}
			// An OAuth server goes through the local proxy (which adds the token), unless the user set an
			// explicit AUTH_TOKEN, which wins. No network here: only a database read.
			if it.Auth == store.AuthOAuth && it.Transport == "remote" && secrets["AUTH_TOKEN"] == "" {
				// the project's own sign-in, or else its Claude account's (the proxy resolves it the same way)
				_, connected, err := l.St.EffectiveMCPOAuth(it.ID, projectID)
				if err != nil {
					return out, err
				}
				if !connected || l.ProxyURL == nil {
					out.NeedsSignIn = append(out.NeedsSignIn, it.Name)
					out.TurnLines = append(out.TurnLines, SignInLine(it.Name))
					continue
				}
				// The proxy URL carries no token, so nothing secret enters the hash or the plugin folder.
				out.MCPServers[it.Name] = map[string]any{"type": "http", "url": l.ProxyURL(projectID, it.Name)}
				out.Allow = append(out.Allow, "mcp__"+it.Name)
				continue
			}
			out.MCPServers[it.Name] = mcpServer(it, ver.Dir, secrets)
			out.Allow = append(out.Allow, "mcp__"+it.Name)
		}
	}
	if len(toolLines) > 0 {
		out.TurnLines = append(append([]string{"Library tools (run them with Bash):"}, toolLines...), out.TurnLines...)
	}
	if len(always) > 0 {
		out.TurnLines = append([]string{AlwaysLoadLine(always)}, out.TurnLines...)
	}
	sort.Slice(out.Skills, func(i, j int) bool { return out.Skills[i].Name < out.Skills[j].Name })

	l.cleanOld(buildRoot, pid, final)
	if pluginItems == 0 {
		return out, nil
	}
	if hit {
		out.PluginDir = final // same content as the previous build
		return out, nil
	}
	manifest, _ := json.Marshal(map[string]string{"name": PluginName, "version": "1",
		"description": "HobStack library for project " + pid})
	if err := os.MkdirAll(filepath.Join(tmp, ".claude-plugin"), 0o755); err != nil {
		return out, err
	}
	if err := os.WriteFile(filepath.Join(tmp, ".claude-plugin", "plugin.json"), manifest, 0o644); err != nil {
		return out, err
	}
	if err := os.Rename(tmp, final); err != nil {
		return out, err
	}
	l.cleanOld(buildRoot, pid, final)
	out.PluginDir = final
	return out, nil
}

// PluginName: the project plugin's name; its skills are called "<PluginName>:<skill>".
const PluginName = "hobstack-library"

// AlwaysLoadLine: the turn's request for the always-loaded skills. In a resumed session the skill is already
// in context, so it is not loaded a second time (it would cost tokens on every turn).
func AlwaysLoadLine(skills []string) string {
	return "Always-on skills: before anything else, load each of these with the Skill tool, unless it is already loaded in this conversation, and follow it: " +
		strings.Join(skills, ", ") + "."
}

// RequestedLine: the turn's request for the skills the user called with "/<name>" at the start of the message.
// skills are the full names ("hobstack-library:x").
func RequestedLine(skills []string) string {
	return "The user asked for these skills in their message: " + strings.Join(skills, ", ") +
		". Load each with the Skill tool, unless it is already loaded in this conversation, and follow it for that message."
}

// inputsHash: hash over everything that influences the plugin's content (installs, versions, secrets, system).
func (l *Lib) inputsHash(projectID int64, installs []store.LibraryInstall) (string, error) {
	key, err := l.hashKey()
	if err != nil {
		return "", err
	}
	h := sha256.New()
	fmt.Fprintf(h, "format=3 os=%s\n", runtime.GOOS)
	for _, in := range installs { // EffectiveInstalls comes sorted by item
		fmt.Fprintf(h, "install %d %d %v\n", in.ItemID, in.VersionID, in.Enabled)
		if !in.Enabled {
			continue
		}
		it, err := l.St.GetLibraryItem(in.ItemID)
		if err != nil {
			continue
		}
		ver, _, err := l.versionOf(it.ID, in.VersionID)
		if err != nil {
			return "", err
		}
		secrets, err := l.St.EffectiveSecrets(projectID, it.ID)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "item %s %s %q %q present=%v\n", it.Kind, it.Name, it.Entry, it.Secrets, dirExists(ver.Dir))
		keys := make([]string, 0, len(secrets))
		for k := range secrets {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		// the hash's name ends up in the folder path, visible to agents: values go in only through an HMAC with a secret key
		mac := hmac.New(sha256.New, key)
		for _, k := range keys {
			fmt.Fprintf(mac, "secret %q=%q\n", k, secrets[k])
		}
		fmt.Fprintf(h, "secrets %v %x\n", keys, mac.Sum(nil))
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}

// hashKey: the HMAC key (32 bytes) from Root/.hashkey (0600); created on first use.
func (l *Lib) hashKey() ([]byte, error) {
	l.keyMu.Lock()
	defer l.keyMu.Unlock()
	if l.key != nil {
		return l.key, nil
	}
	path := filepath.Join(l.Root, ".hashkey")
	if b, err := os.ReadFile(path); err == nil && len(b) == 32 {
		l.key = b
		return b, nil
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(l.Root, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return nil, err
	}
	_ = os.Chmod(path, 0o600)
	l.key = b
	return b, nil
}

// RemoveProjectBuilds deletes the project's builds (with the secret wrappers); on project deletion.
func (l *Lib) RemoveProjectBuilds(projectID int64) {
	mu := l.projectMu(projectID)
	mu.Lock()
	defer mu.Unlock()
	buildRoot := filepath.Join(l.Root, "build")
	pid := strconv.FormatInt(projectID, 10)
	entries, _ := os.ReadDir(buildRoot)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), pid+"-") || strings.HasPrefix(e.Name(), pid+".tmp-") {
			os.RemoveAll(filepath.Join(buildRoot, e.Name()))
		}
	}
}

// NameTakenMsg describes the item that already holds (kind, name): its state and source project. A rejected
// or kept item stays invisible in Library, but keeps its name.
func (l *Lib) NameTakenMsg(kind, name string) string {
	it, err := l.St.FindLibraryItem(kind, name)
	if err != nil {
		return fmt.Sprintf("the library already has a %s named %q", kind, name)
	}
	where := "the library"
	if it.SourceProjectID != 0 && it.Status != store.ItemPublished {
		if p, err := l.St.GetProject(it.SourceProjectID); err == nil {
			where = p.Name
		}
	}
	return fmt.Sprintf("a %s %s named %q already exists in %s", it.Status, kind, name, where)
}

// cleanOld deletes the project's older builds (they have wrappers with secrets), but only those
// unmodified for over 24h, so we do not touch a folder a run still uses.
func (l *Lib) cleanOld(buildRoot, pid, keep string) {
	entries, err := os.ReadDir(buildRoot)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, pid+"-") && !strings.HasPrefix(name, pid+".tmp-") {
			continue
		}
		path := filepath.Join(buildRoot, name)
		if path == keep {
			continue
		}
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > 24*time.Hour {
			os.RemoveAll(path)
		}
	}
}

// versionOf looks for the version among the item's (the install is not validated by the store).
func (l *Lib) versionOf(itemID, versionID int64) (store.LibraryVersion, bool, error) {
	vs, err := l.St.ListLibraryVersions(itemID)
	if err != nil {
		return store.LibraryVersion{}, false, err
	}
	for _, v := range vs {
		if v.ID == versionID {
			return v, true, nil
		}
	}
	return store.LibraryVersion{}, false, nil
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// missingSecret returns the first declared secret that has no value ("" if all have one).
func missingSecret(declared []string, have map[string]string) string {
	for _, s := range declared {
		if have[s] == "" {
			return s
		}
	}
	return ""
}

// buildTool copies the tool into bin/<name>/ and returns the line for the agent and the command path.
// WARNING: the wrapper with secrets (0o700) can be read by any process of the same user, so by agents too;
// it is accepted in the spec (secrets still do not appear in the prompt, in TurnLines or in the agents' database).
// If the tool cannot run, the path is "" and the line explains why.
func (l *Lib) buildTool(tmp, final string, hit bool, it store.LibraryItem, verDir string, secrets map[string]string) (line, path string, err error) {
	entry, err := checkRel(it.Entry)
	if err != nil {
		log.Printf("library: tool %s has a bad entry %q: %v", it.Name, it.Entry, err)
		return fmt.Sprintf("Library tool %s is off: it has no valid entry file.", it.Name), "", nil
	}
	if miss := missingSecret(it.Secrets, secrets); miss != "" {
		return fmt.Sprintf("Library tool %s is off: missing secret %s. Ask the user to add it in the project's Library settings.", it.Name, miss), "", nil
	}
	if len(it.Secrets) > 0 && runtime.GOOS == "windows" {
		return fmt.Sprintf("Library tool %s is off: secrets are not supported on Windows.", it.Name), "", nil
	}
	if fi, err := os.Stat(filepath.Join(verDir, entry)); err != nil || !fi.Mode().IsRegular() {
		return fmt.Sprintf("Library tool %s is off: its entry file %s is missing.", it.Name, entry), "", nil
	}
	dst := filepath.Join(tmp, "bin", it.Name)
	if !hit {
		if err := copyTree(verDir, dst); err != nil {
			return "", "", err
		}
		if err := os.Chmod(filepath.Join(dst, entry), 0o755); err != nil {
			return "", "", err
		}
	}
	cmdPath := filepath.Join(final, "bin", it.Name, entry)
	if len(it.Secrets) > 0 {
		var sb strings.Builder
		sb.WriteString("#!/bin/sh\n")
		for _, name := range it.Secrets {
			if !envName.MatchString(name) {
				return fmt.Sprintf("Library tool %s is off: bad secret name.", it.Name), "", nil
			}
			sb.WriteString("export " + name + "=" + shQuote(secrets[name]) + "\n")
		}
		sb.WriteString("exec \"$(dirname \"$0\")/\"" + shQuote(entry) + " \"$@\"\n")
		if !hit {
			run := filepath.Join(dst, "run")
			if err := os.WriteFile(run, []byte(sb.String()), 0o700); err != nil {
				return "", "", err
			}
			if err := os.Chmod(run, 0o700); err != nil {
				return "", "", err
			}
		}
		cmdPath = filepath.Join(final, "bin", it.Name, "run")
	}
	return fmt.Sprintf("- %s: %s — run: %s", it.Name, it.Description, cmdPath), cmdPath, nil
}

// shQuote puts the value between '...', with ' escaped as '\”.
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func mcpServer(it store.LibraryItem, verDir string, secrets map[string]string) map[string]any {
	if it.Transport == "remote" {
		srv := map[string]any{"type": "http", "url": it.URL}
		if tok := secrets["AUTH_TOKEN"]; tok != "" {
			srv["headers"] = map[string]string{"Authorization": "Bearer " + tok}
		}
		return srv
	}
	args := make([]string, len(it.Args))
	for i, a := range it.Args {
		args[i] = strings.ReplaceAll(a, "${DIR}", verDir)
	}
	env := map[string]string{}
	for _, name := range it.Secrets {
		env[name] = secrets[name]
	}
	return map[string]any{"command": it.Command, "args": args, "env": env}
}
