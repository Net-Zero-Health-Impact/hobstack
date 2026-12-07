package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"hobstack/internal/appprefs"
	"hobstack/internal/autostart"
	"hobstack/internal/cartograph"
	"hobstack/internal/claudecli"
	"hobstack/internal/config"
	"hobstack/internal/draft"
	"hobstack/internal/events"
	"hobstack/internal/library"
	"hobstack/internal/mcp"
	"hobstack/internal/mcpauth"
	"hobstack/internal/mcpregistry"
	"hobstack/internal/opener"
	"hobstack/internal/picker"
	"hobstack/internal/runner"
	"hobstack/internal/selfupdate"
	"hobstack/internal/setup"
	"hobstack/internal/skillsrc"
	"hobstack/internal/store"
	"hobstack/internal/team"
	"hobstack/internal/web"
)

const usage = `%[1]s - local Claude Code agent teams

Usage:
  %[1]s start [--port 7777] [--no-open]
  %[1]s quit [--force]
  %[1]s install [--dir <folder>] [-y]    (Linux; Windows and macOS have installers)
  %[1]s uninstall [--delete-data]
  %[1]s version
`

func main() {
	// no command (double-click on Windows / macOS) or only flags: it is "start"
	if len(os.Args) < 2 || strings.HasPrefix(os.Args[1], "-") && os.Args[1] != "--version" && os.Args[1] != "-v" {
		os.Args = append([]string{os.Args[0], "start"}, os.Args[1:]...)
	}
	// on Windows, started by double-click or at login: no console window; the log goes to a file
	// the log goes to a file in start, once the data folder is known
	background = setupConsole(os.Args[1] == "start")
	var err error
	switch os.Args[1] {
	case "start":
		if menuBarAvailable() {
			// macOS: the Cocoa loop on the main thread, HobStack in a goroutine; at the end the loop stops
			done := make(chan error, 1)
			go func() {
				done <- start(os.Args[2:])
				stopMenuBar()
			}()
			runMenuBar()
			err = <-done
		} else {
			err = start(os.Args[2:])
		}
	case "quit":
		os.Exit(quit(os.Args[2:]))
	case "install":
		os.Exit(install(os.Args[2:]))
	case "uninstall":
		os.Exit(uninstall(os.Args[2:]))
	case "version", "--version", "-v":
		// the update also runs this command on the downloaded binary, as proof that it starts on this machine
		fmt.Println(config.Version)
		return
	default:
		fmt.Printf(usage, config.AppName)
		os.Exit(1)
	}
	var re restartError
	if errors.As(err, &re) {
		// after an update: the port and the database are closed; we start the new binary without reopening the browser
		args := restartArgs(os.Args[1:], re.showWindow)
		log.Printf("starting the new version")
		err = selfupdate.Reexec(re.exe, args)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		if background {
			messageBox("HobStack could not start:\n\n" + err.Error())
		}
		os.Exit(1)
	}
}

// background: started without a terminal (Windows: the GUI exe or only its own console): the log in a file, errors in a MessageBox.
var background bool

// logToFile sends the log (and stdout / stderr) to <date>/hobstack.log; over 10 MB it moves it to .1.
func logToFile(paths config.Paths) error {
	if err := os.MkdirAll(paths.Root, 0o755); err != nil {
		return err
	}
	path := filepath.Join(paths.Root, config.AppName+".log")
	if info, err := os.Stat(path); err == nil && info.Size() > 10<<20 {
		os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	log.SetOutput(f)
	os.Stdout, os.Stderr = f, f
	return nil
}

// prepareData picks the data folder and does the moves only once: ~/.foreman -> ~/.hobstack (the old name),
// then, installed with the installer, ~/.hobstack -> <folder>/data. Returns the old folders, for RewriteDataRoot.
// If the move to the installer's folder does not work (e.g. an old HobStack keeps the database open), it stays on ~/.hobstack.
func prepareData(home string) (config.Paths, []string, error) {
	paths, err := config.Default()
	if err != nil {
		return config.Paths{}, nil, err
	}
	var moved []string
	legacyRoot, err := config.MoveLegacyData(home)
	if err != nil {
		return config.Paths{}, nil, fmt.Errorf("moving data from %s: %w", legacyRoot, err)
	}
	if legacyRoot != "" {
		moved = append(moved, legacyRoot)
	}
	if config.InstallDir() != "" {
		old, err := config.MoveToInstall(home, paths.Root)
		switch {
		case err != nil:
			log.Printf("keeping the data in ~/.%s: cannot move it next to HobStack: %v", config.AppName, err)
			paths = config.PathsAt(home, filepath.Join(home, "."+config.AppName))
		case old != "":
			moved = append(moved, old)
		}
	}
	return paths, moved, nil
}

// quit stops the running HobStack (the installer calls it before replacing the exe).
// Codes: 0 = stopped or was not running, 2 = agents are working (without --force), 1 = error.
func quit(args []string) int {
	fl := flag.NewFlagSet("quit", flag.ExitOnError)
	port := fl.Int("port", 7777, "port of the running HobStack")
	force := fl.Bool("force", false, "quit even if agents are working")
	fl.Parse(args)
	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	if !alreadyRunning(addr) {
		return 0
	}
	body := `{"force":false}`
	if *force {
		body = `{"force":true}`
	}
	req, _ := http.NewRequest("POST", "http://"+addr+"/api/app/quit", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNoContent:
	case http.StatusConflict:
		fmt.Println("agents are working; use --force to quit anyway")
		return 2
	default:
		fmt.Fprintln(os.Stderr, "error: HobStack answered", resp.Status)
		return 1
	}
	// we wait for it to release the port (and the files), at most 30 s
	for range 60 {
		if ln, err := net.Listen("tcp", addr); err == nil {
			ln.Close()
			return 0
		}
		time.Sleep(500 * time.Millisecond)
	}
	fmt.Fprintln(os.Stderr, "error: HobStack did not stop in 30 s")
	return 1
}

// alreadyRunning: a HobStack already answers on the address (started a second time, e.g. double-click or at login).
func alreadyRunning(addr string) bool {
	c := &http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get("http://" + addr + "/api/info")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var info struct {
		Name string `json:"name"`
	}
	return json.NewDecoder(resp.Body).Decode(&info) == nil && info.Name == config.DisplayName
}

// releaseVersion: a release version (1.2.3), not dev or a build after a tag (1.2.3-4-gabc).
var releaseVersion = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// restartError: start stopped because the update put a new binary in place; main starts it.
type restartError struct {
	exe        string
	showWindow bool // the window was open: the new binary reopens it (--show-window)
}

func (restartError) Error() string { return "restart after update" }

func start(args []string) error {
	fl := flag.NewFlagSet("start", flag.ExitOnError)
	port := fl.Int("port", 7777, "port the UI listens on")
	noOpen := fl.Bool("no-open", false, "don't open HobStack automatically")
	showWin := fl.Bool("show-window", false, "open the app window even with --no-open (after an update)")
	fl.Parse(args)

	// started a second time: we open the running HobStack, before touching the data
	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	if alreadyRunning(addr) {
		log.Printf("%s is already running at http://%s", config.DisplayName, addr)
		if !*noOpen && !showRunning(addr) {
			openBrowser("http://" + addr)
		}
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	loginShellPath() // started from Finder / at login: the user's PATH, for the agents
	paths, movedFrom, err := prepareData(home)
	if err != nil {
		return err
	}
	if background {
		if err := logToFile(paths); err != nil {
			messageBox("HobStack cannot write its log: " + err.Error())
		}
	}
	if err := paths.Ensure(); err != nil {
		return fmt.Errorf("cannot create %s: %w", paths.Root, err)
	}
	// Claude Code: if it is missing, HobStack starts anyway (the start page installs it) and starts no runs
	claudeBin := claudecli.Find(home)
	if claudeBin == "" {
		log.Printf("claude: not found; HobStack starts without it (install it from the start page)")
	}
	st, err := store.Open(paths.DB)
	if err != nil {
		return err
	}
	defer st.Close()
	for _, old := range movedFrom {
		// the old path in the agents' instructions and in the briefs becomes the new one
		if err := st.RewriteDataRoot(old, paths.Root); err != nil {
			return fmt.Errorf("updating paths after moving data: %w", err)
		}
		log.Printf("moved data from %s to %s", old, paths.Root)
	}

	// the context is cancelled on Ctrl+C / SIGTERM and reaches all requests,
	// so the SSE connections close by themselves on shutdown
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// the port: taken by something other than HobStack = clear error
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		if alreadyRunning(addr) {
			// second start: we open the HobStack that is already running, without an error
			log.Printf("%s is already running at http://%s", config.DisplayName, addr)
			if !*noOpen && !showRunning(addr) {
				openBrowser("http://" + addr)
			}
			return nil
		}
		return fmt.Errorf("port %d is in use, try --port: %w", *port, err)
	}
	url := "http://" + ln.Addr().String() // the real port, not the one from the flag

	hub := events.NewHub()
	mgr := runner.NewManager(claudeBin, paths.Logs)
	tm := team.New(st, mgr, hub, url)
	if claudeBin == "" {
		tm.Hold(true) // until the user installs it (web.SetClaude releases)
	}
	tm.SetFilesRoot(paths.Projects)
	lib := library.New(filepath.Join(paths.Root, "library"), st)
	// sign-in (OAuth) for remote MCP servers: runs reach them through the local proxy, with a fresh token
	ma := mcpauth.New(st, url)
	lib.ProxyURL = ma.ProxyURL
	tm.SetLibrary(lib)
	// after a restart: old runs become "interrupted", tasks in progress go back to the queue
	// and the teams start by themselves (the pause is set only by the user, with Stop team)
	if err := tm.Recover(); err != nil {
		return fmt.Errorf("recovering state: %w", err)
	}
	go tm.Run(ctx)
	// runs from before the tokens column: the tokens are read only once from the logs
	go backfillTokens(st, paths.Logs)

	// the "New project with AI" wizard: its MCP tokens are resolved before the team's
	sm := setup.New(mgr, url, filepath.Join(paths.Root, "setup"))
	// "Let AI draft this agent": its tokens are resolved before the wizard's and the team's
	dm := draft.New(mgr, url, filepath.Join(paths.Root, "setup"))
	// the project map's cartographer: its tokens are resolved first
	cm := cartograph.New(mgr, st, func(pid int64) { hub.Publish(pid, "map", nil) }, url, filepath.Join(paths.Root, "setup"))
	webSrv := web.New(st, tm, mgr, hub, mcp.NewServer(cm.Wrap(dm.Wrap(sm.Wrap(tm)))),
		web.Dirs{Projects: paths.Projects, Workspaces: paths.Workspaces}, picker.Pick, picker.Available())
	webSrv.SetSetup(sm)
	webSrv.SetClaude(ctx, home, claudeBin == "")
	webSrv.SetDraft(dm)
	webSrv.SetMap(cm)
	webSrv.SetLibrary(lib)
	// one-time Library data for a new install (the Atlassian MCP server); a failure is retried at the next start
	if err := webSrv.SeedLibrary(); err != nil {
		log.Printf("library seed: %v", err)
	}
	// Connect / Disconnect, /oauth/callback and /mcp-proxy/; it also hooks the connect / disconnect
	// callbacks (team.MCPConnected / MCPDisconnected + the "mcp_auth" event)
	webSrv.SetMCPAuth(ma)
	go ma.RefreshLoop(ctx)
	// the local MCP registry catalog: the search in Add MCP server no longer depends on the registry.
	// If it cannot be opened, the search stays directly on the registry (we do not stop the app).
	catPath := filepath.Join(paths.Root, "mcp-registry.db")
	if cat, err := mcpregistry.OpenCatalog(catPath, mcpregistry.NewClient().BaseURL); err != nil {
		log.Printf("mcp catalog: cannot open, search goes to the registry: %v", err)
	} else {
		defer cat.Close()
		webSrv.SetCatalog(cat, ctx)
		go syncCatalog(ctx, cat)
	}
	// the daily check of the Library skill sources (at startup and every hour)
	go syncSkillSources(ctx, st, skillsrc.NewRemote(), home)
	// the "Open" buttons: Finder, editor, browser (the editors are detected now)
	webSrv.SetOpener(opener.New())

	// in-app update: the latest release from GitHub, restart when no agent is running anymore
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	var restart atomic.Bool
	if err != nil {
		log.Printf("update: cannot find the running binary: %v", err)
	} else {
		active := func() int { return max(mgr.ActiveCount(), tm.ActiveCount()) }
		var upd *selfupdate.Updater
		upd = selfupdate.New(exe, selfupdate.Options{Repo: config.UpdateRepo, Version: config.Version}, selfupdate.Deps{
			Active:  active,
			Hold:    tm.Hold,
			Backup:  st.Backup,
			Backups: filepath.Join(paths.Root, "backups"),
			Restart: func() {
				// an automatic update is remembered, so Settings can say so after the restart
				if s := upd.Status(); s.Auto {
					up := &appprefs.Updated{From: s.Current, To: s.Target, At: time.Now()}
					if err := appprefs.Update(paths.Root, func(p *appprefs.Prefs) { p.AutoUpdated = up }); err != nil {
						log.Printf("update: %v", err)
					}
				}
				restart.Store(true)
				stop()
			},
		})
		// only release versions update themselves automatically: a local build is not replaced behind your back
		autoOK := releaseVersion.MatchString(config.Version)
		webSrv.SetUpdater(upd, ctx, autoOK)
		go checkUpdates(ctx, upd)
		if autoOK {
			go autoUpdate(ctx, upd, paths.Root, active)
		}
		// this version has started: the binary from before the update (.prev) is no longer needed, only the current one stays.
		// Only for release versions: local builds keep the .prev made by hand.
		if releaseVersion.MatchString(config.Version) {
			go func() {
				time.Sleep(30 * time.Second)
				selfupdate.CleanupPrevious(exe)
			}()
		}
		// Settings > App: start at login and Quit (HobStack also runs without a terminal)
		logFile := filepath.Join(paths.Root, config.AppName+".log")
		webSrv.SetApp(exe, home, paths.Root, logFile, stop)
		// an official version starts at login by itself, until the user chooses otherwise in Settings;
		// local builds (dev, git describe) do not, so the login is not tied to a working binary
		if config.InstallDir() != "" && releaseVersion.MatchString(config.Version) {
			autostart.SetInstalledVersion(config.Version) // Add/Remove Programs after an in-app update
		}
		if releaseVersion.MatchString(config.Version) {
			if on, err := autostart.Default(paths.Root, home, exe, logFile); err != nil {
				log.Printf("start at login: %v", err)
			} else if on {
				log.Printf("HobStack now starts when you log in (turn it off in Settings > App)")
			}
		}
	}

	srv := &http.Server{
		Handler:           webSrv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}

	// Windows: the icon next to the clock (click = open, menu Open / Quit); removed on shutdown and before restart
	// own window (macOS): size / position from app.json; click on the Dock reopens it
	windowHooks.Lock()
	windowHooks.root = paths.Root
	windowHooks.reopen = func() { openUI(paths.Root, url) }
	windowHooks.Unlock()
	winOK, winReason := windowAvailable()
	webSrv.SetAppWindow(web.AppWindow{Supported: winOK, Reason: winReason, Show: func() { openUI(paths.Root, url) }})

	tr := startTray(func() { openUI(paths.Root, url) }, stop, func() int { return max(mgr.ActiveCount(), tm.ActiveCount()) })
	defer tr.Close()
	// the floating button on the desktop (macOS, Settings > App): click = open, drag = move
	setFloatingHooks(paths.Root, func() { openUI(paths.Root, url) })
	webSrv.SetFloating(web.FloatingButton{Supported: floatingSupported(), Apply: showFloating})
	if floatingSupported() && appprefs.Load(paths.Root).FloatingOn() {
		showFloating(true)
	}
	// system notifications: project finished / something new in Needs you; click = the project
	go notifyLoop(ctx, webSrv, url+"/", func(u string) { openUI(paths.Root, u) })

	log.Printf("%s %s running at %s", config.AppName, config.Version, url)
	log.Printf("data: %s", paths.Root)
	if claudeBin != "" {
		log.Printf("claude: %s", claudeBin)
	}
	if !*noOpen || *showWin {
		openUI(paths.Root, url)
	}

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()

	select {
	case <-ctx.Done():
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}

	wasOpen := windowOpen() // before shutdown: after the update the window reopens
	log.Println("stopping active agents...")
	mgr.Shutdown()
	shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = srv.Shutdown(shCtx)
	if restart.Load() {
		tm.Drain() // a finish in progress completes its writes before the database closes
		if wasOpen {
			closeWindow() // Windows: WebView2 releases the data folder for the new process
		}
		return restartError{exe: exe, showWindow: wasOpen}
	}
	return err
}

// checkUpdates checks a few seconds after startup and then every hour whether a new version exists.
func checkUpdates(ctx context.Context, u *selfupdate.Updater) {
	wait := 5 * time.Second
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if err := u.Check(ctx); err != nil && ctx.Err() == nil {
			log.Printf("update check: %v", err)
		}
		wait = time.Hour
	}
}

// autoUpdate installs a new version by itself when Settings > Updates "Update automatically" is on: it looks
// every minute and starts once no agent has worked for selfupdate.AutoIdle (selfupdate.AutoDue). The update
// then restarts at a moment when no run is going (StartAuto never stops the team while it waits).
func autoUpdate(ctx context.Context, u *selfupdate.Updater, root string, active func() int) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	var idleSince time.Time // since when no agent works; zero = one is working now
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		now := time.Now()
		if active() > 0 {
			idleSince = time.Time{}
			continue
		}
		if idleSince.IsZero() {
			idleSince = now
		}
		p := appprefs.Load(root)
		if !p.AutoUpdateOn() || !selfupdate.AutoDue(u.Status(), p.SkipVersion, now.Sub(idleSince)) {
			continue
		}
		log.Printf("update: installing v%s automatically (no agent worked for %s)", u.Status().Latest, now.Sub(idleSince).Round(time.Minute))
		if err := u.StartAuto(ctx); err != nil && !errors.Is(err, selfupdate.ErrBusy) {
			log.Printf("update: automatic: %v", err)
		}
	}
}

// syncCatalog syncs the MCP catalog at startup and then every hour, when needed (Due).
// Errors stay in the catalog (last_error) and in the log; the next attempt is at the next tick.
func syncCatalog(ctx context.Context, cat *mcpregistry.Catalog) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if cat.Due(time.Now()) {
			err := cat.Sync(ctx)
			// ErrSyncRunning: "Update now" was started from the UI; context cancelled: the app is shutting down
			if err != nil && !errors.Is(err, mcpregistry.ErrSyncRunning) && ctx.Err() == nil {
				log.Printf("mcp catalog: sync: %v", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// syncSkillSources checks the skill sources at startup and then every hour;
// CheckSources skips those checked in the last 24 h and stops at the GitHub limit; home is for plugins.
func syncSkillSources(ctx context.Context, st *store.Store, r *skillsrc.Remote, home string) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if err := skillsrc.CheckSources(ctx, st, r, home, time.Now()); err != nil && ctx.Err() == nil {
			log.Printf("skill sources: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// backfillTokens fills in the tokens of old runs from logs/runs/<id>.jsonl;
// a run without a log, without a result or with 0 tokens gets -1, so it is not read again.
func backfillTokens(st *store.Store, logs string) {
	ids, err := st.RunsWithoutTokens()
	if err != nil {
		log.Printf("tokens backfill: %v", err)
		return
	}
	for _, id := range ids {
		n, ok := runner.LogTokens(filepath.Join(logs, id+".jsonl"))
		if !ok || n == 0 {
			n = -1 // e.g. "session limit": result without tokens
		}
		if err := st.SetRunTokens(id, n); err != nil {
			log.Printf("tokens backfill %s: %v", id, err)
			return
		}
	}
}

// restartArgs: the arguments of the new binary after an update. No browser (--no-open); the window reopens only if
// it was open just now: a --show-window left over from an older restart is removed.
func restartArgs(args []string, showWindow bool) []string {
	out := []string{}
	for _, a := range args {
		if a != "--show-window" && a != "-show-window" {
			out = append(out, a)
		}
	}
	if !slices.Contains(out, "--no-open") && !slices.Contains(out, "-no-open") {
		out = append(out, "--no-open")
	}
	if showWindow {
		out = append(out, "--show-window")
	}
	return out
}

// openUI opens HobStack the way the user chose: own window (default, where it exists) or the browser.
func openUI(root, url string) {
	if ok, _ := windowAvailable(); ok && appprefs.Load(root).OpenIn == appprefs.OpenWindow {
		showWindow(url)
		return
	}
	openBrowser(url)
}

// showRunning asks the already running HobStack to show itself (window or browser, per its preference).
// false = could not (old version without /api/app/show, other response, error): then we open the browser.
func showRunning(addr string) bool {
	allowForeground()
	c := &http.Client{Timeout: 2 * time.Second}
	resp, err := c.Post("http://"+addr+"/api/app/show", "application/json", nil)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusNoContent
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		log.Printf("open manually: %s", url)
	}
}
