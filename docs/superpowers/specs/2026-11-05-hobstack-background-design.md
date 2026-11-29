# HobStack: icon, running without a terminal, start at login

Date: 2026-11-05
Status: requested by the user: "the icon on the exe with that yellow H", "does it start automatically at restart?", "I wouldn't want us to
keep the terminal open for it to work".

## Icon

- assets/icon.png (512) and assets/hobstack.ico (16-256), rendered from the logo in the UI (amber square #f2b544, corners
  9/32, "H" Figtree 700 #2a1d05). favicon.png (64) in the UI.
- cmd/hobstack/rsrc_windows_amd64.syso: RT_ICON + RT_GROUP_ICON, written by scripts/winres (standard library only,
  COFF object with ADDR32NB relocations against .rsrc); go build picks it up on its own for windows/amd64. Regenerated with
  `go run ./scripts/winres assets/hobstack.ico cmd/hobstack/rsrc_windows_amd64.syso`.

## No terminal

- Windows: the release is built with -H windowsgui (no console). The old variant (a console app hidden with
  ShowWindow SW_HIDE) doesn't work on Windows 11: the default console is Windows Terminal, which only minimizes and, when closed,
  stopped HobStack. So that git / claude / powershell started by agents don't open their own windows, at start HobStack gets a
  console without a window: it starts cmd.exe with CREATE_NO_WINDOW, AttachConsole(pid) and stops the cmd; the children inherit the
  console. version / quit / install from a terminal: AttachConsole(ATTACH_PARENT_PROCESS) when stdout is not already
  redirected (cmd doesn't wait for a GUI exe, so the text appears after the prompt). A plain go build stays a console app (hidden
  only with its own console only, as before). The log goes to <data>/hobstack.log (over 10 MB -> .1), startup errors to
  MessageBox.
- Started a second time (port taken by a HobStack: /api/info answers with the name): it opens the browser on the instance
  that is running and exits with 0.
- macOS: double-click in Finder still opens Terminal (it would need an .app); start at login does not.

## Icon next to the clock (Windows)

- cmd/hobstack/tray_windows.go: Shell_NotifyIconW with a hidden window and the message loop on a locked thread
  (runtime.LockOSThread). Icon = group 1 from the exe's resources, at SM_CXSMICON. Click / double-click = open
  HobStack in the browser; right-click = the menu Open HobStack / Quit HobStack (with agents working: MessageBox
  Yes/No first). TaskbarCreated (Explorer restarted) puts it back. Close (defer in start) removes it at shutdown and
  before the restart after an update. The struct sizes (976 / 80 / 48 on x64) are checked at compile time.
- macOS / Linux: none (it would need Cocoa / a Linux tray); it is opened from the browser and stopped from Settings.

## Start at login (internal/autostart), Settings > App

- Windows: HKCU\Software\Microsoft\Windows\CurrentVersion\Run, the value "HobStack" = `"<exe>" start --no-open` (reg.exe).
- macOS: ~/Library/LaunchAgents/app.hobstack.plist (RunAtLoad, the log in ~/.hobstack/hobstack.log, the current process's
  PATH plus ~/.local/bin, /opt/homebrew/bin...: launchd starts with a minimal PATH, and agents need tools).
- Linux: ~/.config/autostart/hobstack.desktop (XDG).
- The binary's path stays the same after an update (in-place swap).
- On by default (requested: "it should be checked automatically"): a release version (X.Y.Z, not dev / git describe) enables it
  at first start (autostart.Default) and writes the marker ~/.hobstack/autostart-chosen; changing it in Settings also writes
  the marker, so an unchecked box stays unchecked. Local builds don't enable it on their own.
- Quit HobStack: POST /api/app/quit; with agents running it asks for confirmation (force), the tasks go back to the queue at the
  next start. API: GET /api/app, PUT /api/app/autostart.

## Windows installer (requested: "mini install: let me choose where the .exe goes, the logs and the rest next to the exe, icon on the desktop")

- installer/hobstack.nsi (NSIS 3, MUI2), built by scripts/build-release.sh with makensis (in CI from apt, mandatory
  through REQUIRE_INSTALLER=1; locally only if it exists): HobStack-Setup-<ver>.exe in the release and in checksums.txt.
- For the current user, no admin: by default %LOCALAPPDATA%\Programs\HobStack, the folder can be chosen. Pages:
  Welcome, Directory, Components (Desktop shortcut, Start menu shortcut, checked), Install, Finish ("Start HobStack").
- Before copying, the new exe (from $PLUGINSDIR) runs `hobstack quit`: it stops the HobStack on the port, whichever
  it is (including an old version started from a zip); code 2 = agents are working -> it asks, then `quit --force`.
- It writes hobstack.portable next to the exe: config.InstallDir() sees it and the data stays in <folder>\data (config.Default).
  At first start config.MoveToInstall moves ~/.hobstack there (only if there is no database there; on error it stays on
  ~/.hobstack), then RewriteDataRoot on the old paths.
- Add/Remove Programs (HKCU\...\Uninstall\HobStack); after an in-app update DisplayVersion is updated
  (autostart.SetInstalledVersion). Uninstall: stops HobStack, deletes the Run key, the shortcuts and the files; the data
  only if you answer Yes (default No).
- `hobstack quit [--force]`: POST /api/app/quit, waits until the port is free (30 s); 0 / 2 / 1.

## macOS: HobStack.app and the menu bar (requested: "and on mac ... install in Applications and ... in the top bar next to the clock")

- cmd/hobstack/menubar_darwin.go (darwin && cgo): NSStatusItem with a template image (menubar.png, 36 px for 18 pt),
  the menu Open HobStack / Quit HobStack (NSAlert with agents working), NSApplicationActivationPolicyAccessory (no
  Dock). init() locks the main goroutine to the main thread; for `start`, main runs start() in a goroutine and
  [NSApp run] on the main thread until stopMenuBar (after which it does the restart / exit). The Objective-C code is in the
  preamble; the //exports are in menubar_exports_darwin.go. Without cgo (CGO_ENABLED=0) there is no bar (tray_other.go).
- scripts/build-mac.sh (macOS only): tar.gz arm64 / amd64 (cgo, MACOSX_DEPLOYMENT_TARGET=11.0, ad-hoc signed) and
  HobStack-<v>.dmg with a universal HobStack.app (lipo; installer/macos/Info.plist with LSUIElement; assets/hobstack.icns),
  ad-hoc signed (codesign --deep -s -), with a link to Applications. Not signed by Apple: the first open asks for Open.
- The update replaces the binary in Contents/MacOS, then selfupdate.afterSwap puts the version in Info.plist and
  signs the bundle again ad-hoc. The data stays in ~/.hobstack.
- Started from Finder or at login the PATH is minimal: loginShellPath takes the PATH from `$SHELL -ilc` (only when TERM is missing).
- release.yml: job `mac` on macos-latest (build-mac.sh, artifact), job `release` on Linux (tests, Linux / Windows,
  the NSIS installer, the mac artifact, scripts/checksums.sh, gh release).

## Linux: tray and `hobstack install`

- cmd/hobstack/tray_linux.go: fyne.io/systray (StatusNotifierItem over DBus, pure Go; the only new dependency, with
  godbus). Without DISPLAY / WAYLAND_DISPLAY it doesn't start. Click = Open; Quit with agents: second click within 10 s.
- `hobstack install [--dir] [-y]`: copies the binary (default ~/.local/share/hobstack), hobstack.portable (data in
  <folder>/data), hobstack.png, ~/.local/share/applications/hobstack.desktop, the icon on the Desktop (gio trusted),
  ~/.local/bin/hobstack; stops the running instance and starts the installed one. `hobstack uninstall [--delete-data]`.

## Only the latest version (requested: "so that the .prev from the first update's version doesn't stay around")

- 30 s after a release version has started, selfupdate.CleanupPrevious deletes <exe>.prev (and a leftover .new):
  .prev exists only while the new version is starting. The database copies stay (the last 3).

## Start at login follows the exe

With the choice already made (autostart-chosen) and start enabled, Default checks at every start of a release version
that the entry (Run / LaunchAgent / .desktop) contains the current exe's path and rewrites it otherwise. Real case:
HobStack started first from the Desktop (v1.0.3), then installed with the installer: Run still pointed to the exe on the Desktop.
Turned off by the user, it stays off.
