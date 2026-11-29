# HobStack: its own window, no browser

Date: 2026-11-18
Status: requested by the user: "could we make hobstack a program of its own, without a browser?", then "let's do this
with the program, let's get rid of the browser. Default comes with open in app window, only linux is stuck on the browser". Chosen:
thin per-platform layers (option 1), a single window.

## Why

HobStack already runs as an application (menu bar on macOS, icon next to the clock on Windows, start at login), but the UI
opens in a browser tab, mixed in with the rest of the tabs. The user wants a program of its own: a click on the
icon = the HobStack window.

## Goal

- macOS and Windows: HobStack opens in a native window that shows the current UI (the same HTML / JS from
  127.0.0.1:<port>), through the system's web engine: WKWebView on macOS, WebView2 on Windows.
- Default "App window". In Settings > App you can choose "Browser" (today's behavior).
- Linux: stays on the browser, with no choice (the setting does not appear).

## Non-goals

- No rewritten native UI; no Electron / Wails / webview_go.
- No multiple windows and no tabs in the window: a single window; Cmd/Ctrl+K jumps between projects.
- No window on Linux (WebKitGTK would require cgo and installed libraries).
- The HTTP server stays exactly as it is: the agents need it (MCP on /mcp/<token>), and "Browser" uses it directly.

## Anti-goals (it would be a failure even if it works)

- Actions that work in the browser but not in the window: a confirm() that returns false without asking (Delete, Mark all
  done, Quit), a Download that does nothing, Cmd+C / Cmd+V that do not work, an external link that replaces the UI in
  the window with no way back.
- A Windows build that requires cgo (the release is CGO_ENABLED=0, cross-compiled from CI).
- A window that appears at start at login (autostart must stay silent).

## Approaches considered

1. **Thin per-platform layers (chosen).** macOS: WKWebView written in Objective-C in the cgo preamble next to the menu
   bar (menubar_darwin.go already has Cocoa, the main thread and [NSApp run]); no new library. Windows:
   github.com/jchv/go-webview2 (pure Go, no cgo; loads WebView2Loader from memory). A single new dependency,
   the builds stay as they are.
2. **webview/webview_go**: one library for all platforms, but it requires cgo on Windows too: it would break today's release
   build. Rejected.
3. **Wails**: a full framework (bundling, bridge, build tool); it would shift the project structure for little gain,
   because we already have the tray, the .app bundle, the installer and the update. Rejected.

## How it behaves

### Start and opening
- `start` without `--no-open`, in App window mode: after the server listens, it opens the window on the real URL (instead of
  openBrowser). In Browser mode: openBrowser, as today.
- `--no-open` (autostart at login, restart after update) opens nothing. Exception: restart after update with the window
  open: the window reopens (a new flag, e.g. `--show-window`, added by main at Reexec only if the window was
  open).
- "Open HobStack" from the menu bar / a click on the Windows icon: shows the window (creates it if closed, brings it to the
  front if it exists). In Browser mode: openBrowser.
- Started a second time (alreadyRunning): asks the running instance to show its window (new endpoint POST
  /api/app/show, localhost only like the whole API) and exits with 0. If the old instance does not know the endpoint (404) or is in
  Browser mode, openBrowser as today.

### The window
- The window title follows document.title ("<Project> · <Section> — HobStack").
- The size and position are remembered (macOS: setFrameAutosaveName; Windows: in the settings file, see below). The first
  time: 1400x900, centered, limited to the screen.
- Closing the window (red / X / Cmd+W) only hides or destroys it; HobStack stays running in the menu bar / next to the
  clock, as today when you close the tab.
- macOS: while the window is open the application has an icon in the Dock and a menu (NSApplicationActivationPolicyRegular); on
  closing it goes back to Accessory (menu bar only). A click on the Dock icon = show the window.
- macOS, the application menu: HobStack (About, Settings… = #/settings, Quit HobStack Cmd+Q), Edit (Undo, Redo, Cut, Copy,
  Paste, Select All: without them Cmd+C / Cmd+V do not work in WKWebView), View (Reload Cmd+R), Window (Minimize, Close Cmd+W).
  Cmd+Q = the same path as "Quit HobStack" from the menu bar (with the confirmation when agents are working). The other shortcuts
  (Cmd+K, Cmd+P, Cmd+F, Cmd+Shift+C...) reach the page: the menu does not claim them.
- macOS, back / zoom (my decision: what the browser gave for free): View also has Back (Cmd+[), Forward (Cmd+]), Zoom In
  (Cmd+=), Zoom Out (Cmd+-), Actual Size (Cmd+0); allowsBackForwardNavigationGestures (swipe) turned on. The zoom level is
  kept in app.json next to the window size. Windows: WebView2 already has Alt+Left / Ctrl+zoom; the zoom is kept the same way.
- macOS, HobStack.app opened from Finder / Spotlight / Dock while it is already running: LaunchServices sends reopen
  (applicationShouldHandleReopen:), it does not go through alreadyRunning: it shows the window (in Browser mode: openBrowser).
  Start at login is not affected (the LaunchAgent runs the binary with start --no-open, without reopen).
- Windows: Ctrl+C / Ctrl+V work from WebView2; Alt+F4 closes the window (HobStack stays next to the clock).

### What has to be done explicitly in the window
- **confirm() / alert() / prompt()**: macOS: WKUIDelegate (runJavaScriptConfirmPanel... / Alert... / TextInput...) with
  NSAlert as a sheet on the window. Windows: WebView2 shows them by itself (to be verified).
- **Download** (a[download], ?download=1): in the window, the UI intercepts the click (a global listener in app.js, active
  only in the window) and asks the server to save the file in the user's Downloads folder (new endpoint, e.g.
  POST /api/app/download {url, name}; the server calls its own internal handler, it does not make a network request; unique name
  "name (2).ext"); a toast "Saved to Downloads" with "Show in Finder / Explorer" (the existing opener.Reveal). The same path on
  both platforms, without native download APIs. Internal paths only (/api/...).
- **Choosing files** (<input type=file>: Attach files, Upload, new project, Brainstorm): macOS:
  runOpenPanelWithParameters with NSOpenPanel (multiple according to the parameters); without it Upload does nothing. Windows: WebView2
  has it by itself.
- **External links** (any origin other than 127.0.0.1:<port>: GitHub, skills.sh, links from markdown): they open
  in the system browser, the window stays in place. macOS: decidePolicyForNavigationAction; Windows: NavigationStarting
  / NewWindowRequested.
- **target=_blank and window.open to internal pages** (files /api/files/..., brainstorm, Cmd+Enter from the switcher):
  - Cmd+Enter from the switcher (newTab): in the window it navigates in the same window (a single window).
  - _blank links to files: in the system browser (rare; the pictures already have image-viewer, Files has Open / Download).
- **How the UI knows it is in the window**: the window injects at the creation of every document `window.hobstackApp =
  {platform: "darwin"|"windows"}` (WKUserScript / AddScriptToExecuteOnDocumentCreated). In the browser it is missing.

### The "Open in" setting
- Settings > App, only on macOS / Windows: "Open HobStack in: App window / Browser" (radio). Default App window.
- It is kept in a file in the data folder (like the autostart-chosen marker), e.g. `<date>/app.json`
  `{"openIn": "window"|"browser", "window": {x, y, w, h}}`; a missing file = App window. GET /api/app also returns
  openIn + windowSupported; PUT /api/app/open-in changes it. The change takes effect at the next opening (an open
  window does not close by itself).
- If the window cannot be created (Windows without the WebView2 Runtime, rare on 10/11): log + openBrowser, once per
  start; Settings shows "App window is not available: <reason>" and the radio is disabled.

### Page data
- localStorage / sessionStorage live in the web engine's profile, separate from the browser: the UI preferences (drawer,
  recent projects, the chosen category...) start from zero in the window. Accepted.
- Windows: the WebView2 data folder in `<date>/webview2` (not next to the exe: installed in Program Files it cannot be written).
- macOS: the default WKWebView store (persistent, on the application's bundle id). Started without a bundle (go run / the binary
  from the tar.gz) it works too, with the process's store.

## Where the code lives (proposal, the builder may change it)
- macOS: cmd/hobstack/window_darwin.go (+ the exports in the exports file), next to menubar_darwin.go; the same main
  thread and the same [NSApp run] loop.
- Windows: cmd/hobstack/window_windows.go with go-webview2, on a thread of its own (runtime.LockOSThread) with its own message
  loop, like tray_windows.go. Created on demand, destroyed on close, recreated at the next Open.
- Linux / others: window_other.go with windowAvailable() = false.
- The settings: a small package (e.g. internal/appprefs) or in config; the endpoints in internal/web next to /api/app.
- UI: app-settings.js (the radio), app.js (download, _blank, newTab in the window).

## Verification
- `go vet`, `go build -race`, cross-compile darwin/arm64 and windows (CGO_ENABLED=0), the existing tests.
- Manual on macOS (a build with cgo, and from HobStack.app): opening from the menu bar, Dock, a second start, Cmd+Q with active
  agents, confirm() on Delete task, Download from Files, a GitHub link from Settings > Version, Cmd+C / Cmd+V in chat,
  the window title, restart after update with the window open, autostart without a window.
- Windows: the same list on a Windows machine (or VM), including without the WebView2 Runtime -> browser.

## Notes for the builder (from verification)
- macOS: to verify that WKWebView loads http://127.0.0.1 from HobStack.app; if App Transport Security stops it,
  NSAllowsLocalNetworking in installer/macos/Info.plist. And from the binary without a bundle.
- Windows: if go-webview2 does not allow hiding the window (Run ends on close), the window is destroyed and
  recreated at the next Open (already allowed above).

## Left to the builder
- The exact API of go-webview2 and the version (pinned, older than 2 weeks), the file structure, the names of the
  endpoints, how the download handler is called internally, the threading details.

## Decisions when implementing on Windows (2026-11-19)
- Library: github.com/wailsapp/go-webview2 v1.0.23 instead of jchv/go-webview2 (jchv does log.Fatal on any WebView2
  error and has no zoom; wails has an error callback, ZoomFactor and the runtime check). Still pure Go.
- The library's error callback ends with os.Exit: ours hides the window, opens the browser and stops the
  window's thread (select{}), so the server keeps going.
- External navigation, target=_blank, window.open and the title: through an injected script (window_shim.js), not through
  NavigationStarting / NewWindowRequested (the library does not bind them). A navigation started in another way (a form with target=_blank) is not
  caught; HobStack has no such thing.
- The window hides on close (it is not destroyed): we have our own WndProc.
