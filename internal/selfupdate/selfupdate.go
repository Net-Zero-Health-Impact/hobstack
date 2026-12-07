// Package selfupdate updates HobStack from the GitHub releases: it checks the latest release
// (semver tag, e.g. v1.1.0), and on request downloads the archive for the current platform, verifies the sha256 from
// checksums.txt, runs the new binary once ("version") as a probe, puts it in place of the old one (the old one
// stays as <exe>.prev), waits for no agent to be running, makes a copy of the database and restarts.
package selfupdate

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The states of an update.
const (
	StateIdle       = "idle"       // nothing in progress
	StateUpdating   = "updating"   // download, verification, replacing the binary (Step says which)
	StateWaiting    = "waiting"    // the new binary is in place; waiting for the agents to finish
	StateRestarting = "restarting" // the app is stopping and starting the new version
	StateInstalled  = "installed"  // the new binary is in place, but the restart was cancelled (or the database copy failed)
	StateFailed     = "failed"     // Error says why; nothing changed
)

// MaxDownload: a release archive cannot be larger (the binary is ~20 MB).
const MaxDownload = 300 << 20

// Status is what the UI sees.
type Status struct {
	Current  string `json:"current"`            // the running version, e.g. "1.0.0"; "dev" = local build without a version
	Dev      bool   `json:"dev"`                // build without a version: does not propose updates by itself
	Revision string `json:"revision,omitempty"` // the commit the binary was built from (short)
	Platform string `json:"platform"`           // e.g. darwin/arm64

	Latest     string    `json:"latest,omitempty"` // the latest release, without "v"; "" = no release (yet)
	LatestName string    `json:"latestName,omitempty"`
	Notes      string    `json:"notes,omitempty"` // the release notes (Markdown)
	URL        string    `json:"url,omitempty"`   // the release page on GitHub
	Published  time.Time `json:"published,omitzero"`
	Available  bool      `json:"available"`        // Latest is newer than Current
	CanUpdate  bool      `json:"canUpdate"`        // the archive for the platform exists and the binary can be replaced
	Reason     string    `json:"reason,omitempty"` // why it cannot (when a release exists)

	CheckedAt  time.Time `json:"checkedAt,omitzero"`
	CheckError string    `json:"checkError,omitempty"`
	Checking   bool      `json:"checking"`

	State   string `json:"state"`
	Step    string `json:"step,omitempty"`
	Error   string `json:"error,omitempty"`
	Waiting int    `json:"waiting"`          // how many agents are still running (StateWaiting)
	Target  string `json:"target,omitempty"` // the version being installed
	Auto    bool   `json:"auto"`             // the update in progress was started by itself (StartAuto), not by the user
}

// Deps ties the update to the rest of the app.
type Deps struct {
	Active  func() int              // how many claude runs are running now
	Hold    func(on bool)           // stops / resumes starting new runs
	Backup  func(path string) error // the database copy (VACUUM INTO)
	Restart func()                  // stops the app; main starts the new binary
	Backups string                  // the folder with the database copies
}

// Options: where the releases come from.
type Options struct {
	Repo    string // owner/name on GitHub
	API     string // "" = https://api.github.com (or HOBSTACK_UPDATE_URL)
	Version string // the current binary's version (config.Version)
	Client  *http.Client
}

type asset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	Size int64  `json:"size"`
}

type release struct {
	Tag       string    `json:"tag_name"`
	Name      string    `json:"name"`
	Body      string    `json:"body"`
	URL       string    `json:"html_url"`
	Published time.Time `json:"published_at"`
	Assets    []asset   `json:"assets"`
	Draft     bool      `json:"draft"`
	Pre       bool      `json:"prerelease"`
}

// Updater holds the update's state. The methods are safe to call from several goroutines.
type Updater struct {
	exe     string
	deps    Deps
	opt     Options
	version string

	mu        sync.Mutex
	st        Status
	rel       *release      // the latest release found
	cancel    chan struct{} // closed by Cancel while waiting for the agents
	running   bool          // one update at a time
	installed string        // the version already put in place of the binary (restart cancelled); "Restart now" no longer downloads it
}

// New prepares the update for the exe binary.
func New(exe string, opt Options, deps Deps) *Updater {
	if opt.API == "" {
		opt.API = os.Getenv("HOBSTACK_UPDATE_URL")
	}
	if opt.API == "" {
		opt.API = "https://api.github.com"
	}
	opt.API = strings.TrimRight(opt.API, "/")
	if opt.Client == nil {
		opt.Client = &http.Client{Timeout: 5 * time.Minute}
	}
	v := strings.TrimPrefix(strings.TrimSpace(opt.Version), "v")
	if v == "" {
		v = "dev"
	}
	u := &Updater{exe: exe, deps: deps, opt: opt, version: v}
	u.st = Status{Current: v, Dev: v == "dev", Revision: revision(), Platform: runtime.GOOS + "/" + runtime.GOARCH, State: StateIdle}
	return u
}

// revision: the short commit the binary was built from (go build sets it by itself in a git repo).
func revision() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, s := range bi.Settings {
		if s.Key == "vcs.revision" && len(s.Value) >= 7 {
			return s.Value[:7]
		}
	}
	return ""
}

// Status returns a copy of the state.
func (u *Updater) Status() Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.st
}

func (u *Updater) set(f func(*Status)) {
	u.mu.Lock()
	f(&u.st)
	u.mu.Unlock()
}

// end sets an update's final state and ends it in the same step, so a Start right after works.
func (u *Updater) end(f func(*Status)) {
	u.mu.Lock()
	f(&u.st)
	u.running = false
	u.mu.Unlock()
}

// Check asks GitHub for the latest release.
func (u *Updater) Check(ctx context.Context) error {
	u.mu.Lock()
	if u.st.Checking || u.running {
		u.mu.Unlock()
		return nil
	}
	u.st.Checking = true
	u.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	rel, err := u.latest(ctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	u.st.Checking = false
	if err != nil {
		u.st.CheckError = err.Error()
		return err
	}
	u.st.CheckError = ""
	u.st.CheckedAt = time.Now()
	u.rel = rel
	u.describe(rel)
	return nil
}

// describe completes Status from the release (rel nil = no release published). Called with mu locked.
func (u *Updater) describe(rel *release) {
	s := &u.st
	s.Latest, s.LatestName, s.Notes, s.URL, s.Published = "", "", "", "", time.Time{}
	s.Available, s.CanUpdate, s.Reason = false, false, ""
	if rel == nil {
		return
	}
	s.Latest = strings.TrimPrefix(rel.Tag, "v")
	s.LatestName, s.Notes, s.URL, s.Published = rel.Name, rel.Body, rel.URL, rel.Published
	s.Available = !s.Dev && Newer(s.Latest, u.version)
	if _, ok := findAsset(rel, archiveName(s.Latest)); !ok {
		s.Reason = "This release has no download for " + s.Platform + "."
		return
	}
	if _, ok := findAsset(rel, "checksums.txt"); !ok {
		s.Reason = "This release has no checksums.txt, so the download cannot be verified."
		return
	}
	if err := writable(filepath.Dir(u.exe)); err != nil {
		s.Reason = "HobStack cannot write to " + filepath.Dir(u.exe) + ", so it cannot replace itself. Download the new version by hand."
		return
	}
	s.CanUpdate = true
}

// latest returns the release with the highest version (nil = none). We do not use /releases/latest:
// GitHub marks as "Latest" the release published last, not the highest version (two tags pushed
// at once can be published in any order). The list comes with the newest first; 30 is enough.
func (u *Updater) latest(ctx context.Context) (*release, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", u.opt.API+"/repos/"+u.opt.Repo+"/releases?per_page=30", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "HobStack/"+u.version)
	resp, err := u.opt.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot reach GitHub: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil // no release published yet
	}
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return nil, fmt.Errorf("GitHub answered %s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	var list []release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&list); err != nil {
		return nil, fmt.Errorf("reading the releases: %w", err)
	}
	var best *release
	for i := range list {
		r := &list[i]
		// drafts and pre-releases are not proposed; nor are tags that are not simple versions
		if r.Draft || r.Pre {
			continue
		}
		if _, pre, ok := parse(r.Tag); !ok || pre != "" {
			continue
		}
		if best == nil || Newer(r.Tag, best.Tag) {
			best = r
		}
	}
	return best, nil
}

// archiveName: the archive's name for the current platform (scripts/build-release.sh).
func archiveName(version string) string {
	ext := ".tar.gz"
	if runtime.GOOS == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("hobstack_%s_%s_%s%s", version, runtime.GOOS, runtime.GOARCH, ext)
}

func binaryName() string {
	if runtime.GOOS == "windows" {
		return "hobstack.exe"
	}
	return "hobstack"
}

func findAsset(rel *release, name string) (asset, bool) {
	for _, a := range rel.Assets {
		if a.Name == name {
			return a, true
		}
	}
	return asset{}, false
}

func writable(dir string) error {
	f, err := os.CreateTemp(dir, ".hobstack-write-*")
	if err != nil {
		return err
	}
	f.Close()
	return os.Remove(f.Name())
}

// ErrBusy: an update is already in progress.
var ErrBusy = errors.New("an update is already in progress")

// Start installs the latest release in the background (ctx lives as long as the app). Errors end up in Status.
// It stops new runs while it waits for the running ones to finish (the user asked for it now).
func (u *Updater) Start(ctx context.Context) error { return u.start(ctx, false) }

// StartAuto is the automatic update (Settings > Updates): the same steps, but while agents are running
// it only waits, without stopping new runs; it restarts at a moment when none runs.
func (u *Updater) StartAuto(ctx context.Context) error { return u.start(ctx, true) }

// AutoIdle: how long no agent must have worked before the automatic update starts, so it does not
// land between two steps of the same chain of tasks.
const AutoIdle = 5 * time.Minute

// AutoDue: the automatic update should start now: a newer release that can be installed, not skipped,
// nothing in progress (a failed one waits for the user) and no agent working for at least AutoIdle.
func AutoDue(s Status, skipped string, idleFor time.Duration) bool {
	return !s.Dev && s.Available && s.CanUpdate && s.State == StateIdle && !s.Checking &&
		s.Latest != "" && s.Latest != skipped && idleFor >= AutoIdle
}

func (u *Updater) start(ctx context.Context, auto bool) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.running {
		return ErrBusy
	}
	if u.rel == nil || u.st.Latest == "" {
		return errors.New("no release to install; check for updates first")
	}
	if !u.st.CanUpdate {
		return errors.New(u.st.Reason)
	}
	if !u.st.Available && !u.st.Dev && u.installed != u.st.Latest {
		return errors.New("you already have the latest version")
	}
	u.running = true
	u.cancel = make(chan struct{})
	u.st.State, u.st.Step, u.st.Error, u.st.Waiting, u.st.Target, u.st.Auto = StateUpdating, "Downloading", "", 0, u.st.Latest, auto
	go u.run(ctx, *u.rel, u.st.Latest, u.cancel, auto)
	return nil
}

// Cancel stops waiting for the agents: the new binary stays in place and starts at the next restart.
func (u *Updater) Cancel() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.running || u.st.State != StateWaiting || u.cancel == nil {
		return false
	}
	close(u.cancel)
	u.cancel = nil
	return true
}

func (u *Updater) run(ctx context.Context, rel release, target string, cancel chan struct{}, auto bool) {
	restarting := false
	defer func() {
		if !restarting {
			u.mu.Lock()
			u.running = false
			u.mu.Unlock()
		}
	}()
	u.mu.Lock()
	ready := u.installed == target
	u.mu.Unlock()
	if !ready {
		if err := u.install(ctx, rel, target); err != nil {
			log.Printf("update: %v", err)
			u.end(func(s *Status) { s.State, s.Step, s.Error = StateFailed, "", err.Error() })
			return
		}
	}
	u.restartWhenIdle(ctx, target, cancel, auto)
	restarting = u.Status().State == StateRestarting
}

// install downloads, verifies and puts the target version's binary in place of the current one.
func (u *Updater) install(ctx context.Context, rel release, target string) error {
	arch, _ := findAsset(&rel, archiveName(target))
	sums, _ := findAsset(&rel, "checksums.txt")

	// 1. expected sha256, from checksums.txt
	var want string
	{
		body, err := u.download(ctx, sums.URL, 1<<20)
		if err != nil {
			return fmt.Errorf("downloading checksums.txt: %w", err)
		}
		want = checksumFor(body, arch.Name)
		if want == "" {
			return fmt.Errorf("checksums.txt has no line for %s", arch.Name)
		}
	}

	// 2. the archive, verified
	data, err := u.download(ctx, arch.URL, MaxDownload)
	if err != nil {
		return fmt.Errorf("downloading %s: %w", arch.Name, err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != want {
		return fmt.Errorf("the download of %s is damaged (sha256 %s, expected %s); nothing changed", arch.Name, got[:12], want[:12])
	}

	// 3. the binary from the archive, next to the current one
	u.set(func(s *Status) { s.Step = "Unpacking" })
	bin, err := extract(arch.Name, data, binaryName())
	if err != nil {
		return err
	}
	next := u.exe + ".new"
	os.Remove(next)
	if err := os.WriteFile(next, bin, 0o755); err != nil {
		return fmt.Errorf("writing the new binary: %w", err)
	}

	// 4. probe: the new binary starts on this machine and has the expected version
	u.set(func(s *Status) { s.Step = "Checking the new version" })
	vctx, vcancel := context.WithTimeout(ctx, 20*time.Second)
	out, err := exec.CommandContext(vctx, next, "version").Output()
	vcancel()
	if got := strings.TrimSpace(string(out)); err != nil || got != target {
		os.Remove(next)
		if err != nil {
			return fmt.Errorf("the new version does not start on this machine (%v); nothing changed", err)
		}
		return fmt.Errorf("the new binary says it is %q, expected %s; nothing changed", got, target)
	}

	// 5. in place of the old one (the old one stays .prev)
	u.set(func(s *Status) { s.Step = "Installing" })
	if err := swap(u.exe, next); err != nil {
		os.Remove(next)
		return fmt.Errorf("replacing the binary failed: %w", err)
	}
	afterSwap(u.exe, target) // macOS: Info.plist and the HobStack.app signature
	u.mu.Lock()
	u.installed = target
	u.mu.Unlock()
	return nil
}

func (u *Updater) download(ctx context.Context, url string, max int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "HobStack/"+u.version)
	resp, err := u.opt.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("larger than %d MB", max>>20)
	}
	return data, nil
}

// checksumFor finds the sha256 for name in the sha256sum format ("<hash>  <name>").
func checksumFor(body []byte, name string) string {
	sc := bufio.NewScanner(bytes.NewReader(body))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name && len(f[0]) == 64 {
			return strings.ToLower(f[0])
		}
	}
	return ""
}

// extract takes the bin file from the archive root (.tar.gz or .zip).
func extract(archive string, data []byte, bin string) ([]byte, error) {
	if strings.HasSuffix(archive, ".zip") {
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", archive, err)
		}
		for _, f := range zr.File {
			if strings.TrimPrefix(f.Name, "./") == bin {
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				defer rc.Close()
				return io.ReadAll(io.LimitReader(rc, MaxDownload))
			}
		}
		return nil, fmt.Errorf("%s has no %s", archive, bin)
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", archive, err)
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil, fmt.Errorf("%s has no %s", archive, bin)
		}
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", archive, err)
		}
		if h.Typeflag == tar.TypeReg && strings.TrimPrefix(h.Name, "./") == bin {
			return io.ReadAll(io.LimitReader(tr, MaxDownload))
		}
	}
}

// restartWhenIdle waits for no agent to be running, makes the database copy and restarts.
// Cancel (or a failed copy) leaves the new binary in place, for the next start.
// gentle (the automatic update): new runs keep starting while it waits; the hold comes only at a moment
// with no run, and if one started just then, it lets go and waits again.
func (u *Updater) restartWhenIdle(ctx context.Context, target string, cancel chan struct{}, gentle bool) {
	held := false
	hold := func(on bool) {
		if held != on {
			u.deps.Hold(on)
			held = on
		}
	}
	defer hold(false)
	// the manual update: no new runs start while we wait
	if !gentle {
		hold(true)
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		n := u.deps.Active()
		if n == 0 && gentle {
			// hold, then look again: a run may have started between the count and the hold
			hold(true)
			if n = u.deps.Active(); n > 0 {
				hold(false)
			}
		}
		if n == 0 {
			break
		}
		u.set(func(s *Status) { s.State, s.Step, s.Waiting = StateWaiting, "", n })
		select {
		case <-ctx.Done():
			return
		case <-cancel:
			u.end(func(s *Status) {
				s.State, s.Waiting = StateInstalled, 0
				s.Error = "Restart cancelled. Version " + target + " is installed and starts the next time HobStack starts."
			})
			return
		case <-tick.C:
		}
	}

	// the database copy, then restart
	u.set(func(s *Status) { s.State, s.Step, s.Waiting = StateUpdating, "Backing up the database", 0 })
	if u.deps.Backup != nil && u.deps.Backups != "" {
		if err := u.backup(); err != nil {
			u.end(func(s *Status) {
				s.State, s.Step = StateInstalled, ""
				s.Error = "The database backup failed, so HobStack did not restart: " + err.Error() +
					". Version " + target + " is installed and starts the next time HobStack starts."
			})
			return
		}
	}
	u.set(func(s *Status) { s.State, s.Step = StateRestarting, "" })
	held = false // the process stops anyway (the deferred hold(false) does nothing)
	log.Printf("update: restarting with %s", target)
	u.deps.Restart()
}

// backup writes a copy of the database and keeps only the last 3.
func (u *Updater) backup() error {
	if err := os.MkdirAll(u.deps.Backups, 0o755); err != nil {
		return err
	}
	name := "hobstack-" + time.Now().Format("20060102-150405") + "-" + u.version + ".db"
	if err := u.deps.Backup(filepath.Join(u.deps.Backups, name)); err != nil {
		return err
	}
	old, _ := filepath.Glob(filepath.Join(u.deps.Backups, "hobstack-*.db"))
	// names start with the date, so alphabetical order is chronological
	for len(old) > 3 {
		os.Remove(old[0])
		old = old[1:]
	}
	return nil
}

// swap puts next in place of exe; the old exe becomes exe.prev. On Windows a running binary
// can be renamed, but not overwritten, so always through rename.
func swap(exe, next string) error {
	prev := exe + ".prev"
	os.Remove(prev)
	if err := os.Rename(exe, prev); err != nil {
		return err
	}
	if err := os.Rename(next, exe); err != nil {
		os.Rename(prev, exe) // back
		return err
	}
	return nil
}

// describeSuffix: what git describe adds after a tag ("-3-g657c1cf", "-dirty"): a build made after the version.
var describeSuffix = regexp.MustCompile(`^-\d+-g[0-9a-f]+(-dirty)?$|^-dirty$`)

// Newer says whether the latest version is newer than current ("1.2.0", "v1.2.0", "1.1.0-3-gabc", "1.2.0-rc1").
// A version that cannot be read is never newer.
func Newer(latest, current string) bool {
	lc, lpre, ok1 := parse(latest)
	cc, cpre, ok2 := parse(current)
	if !ok1 || !ok2 || lpre != "" {
		return false // releases have simple versions; a pre-version is not proposed
	}
	for i := range 3 {
		if lc[i] != cc[i] {
			return lc[i] > cc[i]
		}
	}
	// same number: it is newer only than a pre-version (1.2.0-rc1), not than a build made after the tag
	return cpre != "" && !describeSuffix.MatchString(cpre)
}

func parse(v string) (core [3]int, pre string, ok bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v, pre = v[:i], v[i:]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return core, "", false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return core, "", false
		}
		core[i] = n
	}
	return core, pre, true
}

// CleanupPrevious deletes the binary from before the last update (<exe>.prev) and a leftover .new, after the new
// version has started: only the current version remains. On Windows the old process may still hold the file for a few
// seconds after restart, so it tries once more.
func CleanupPrevious(exe string) {
	for _, p := range []string{exe + ".prev", exe + ".new"} {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		if err := os.Remove(p); err != nil {
			time.Sleep(10 * time.Second)
			if err := os.Remove(p); err != nil {
				log.Printf("update: cannot remove %s: %v", p, err)
			}
		}
	}
}
