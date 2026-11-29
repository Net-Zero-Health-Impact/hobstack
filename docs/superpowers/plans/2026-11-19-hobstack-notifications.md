# System Notifications Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** HobStack sends system notifications when a project that was working has stopped and when something new appears in Needs you; they can be turned off globally (Settings > App) or per project.

**Architecture:** The new package `internal/notify` holds only the logic (a `Watcher` that receives project snapshots and returns the notifications to send; no system calls, testable). `internal/web` builds the snapshots (the same sources as "N need you"), tracks who is looking at which project (reported by the page) and the settings. `cmd/hobstack` runs the loop (every 5 s) and sends the native notification per system; click = the project in the window / browser.

**Tech Stack:** Go (stdlib, cgo on macOS with UserNotifications), Win32 Shell_NotifyIconW (NIF_INFO), notify-send on Linux, vanilla JS.

**Spec:** docs/superpowers/specs/2026-11-19-hobstack-notifications-design.md

## Global Constraints
- `go vet ./...` and `go build -race` pass; cross-compile `GOOS=darwin GOARCH=arm64` and `GOOS=windows` (the Windows release is CGO_ENABLED=0).
- JS checked as a module (.mjs + `node --check`).
- User-visible texts in English; code comments in Romanian.
- Minimal dependencies: nothing new in go.mod.
- Quiet: 60 s; Needs you gathering: 10 s; loop: every 5 s.
- Settings on by default (global and per project).

## Review Focus
1. Starting HobStack with items already in Needs you and projects already stopped: no notification at startup (the existing items are "seen").
2. A short pause between two agents (< 60 s) does not give "finished"; a new run within the 60 s cancels the count.
3. A card whose count grows (same id, count++) does not give a new notification; a closed card and another new one does give a notification.
4. A paused project (Stop team) with tasks in Queued: it is "stopped" (not "busy"), so it gives "finished" if it worked.
5. Page closed without blur: "viewing" expires (45 s), the notifications come back.

---

### Task 1: The notification logic (`internal/notify`)

**Files:**
- Create: `internal/notify/notify.go`, `internal/notify/notify_test.go`

**Interfaces:**
- Produces:
  ```go
  type Item struct{ Key, Line string }            // Key stable ("q:12", "a:5", "s:41"...), Line = the short line
  type Snapshot struct {
      ProjectID int64; Name string
      Busy     bool  // active run or a task that an agent can take now
      TaskWork bool  // a run on a task is active now
      Done     int   // tasks Done now
      Needs    []Item
      Enabled  bool  // the project's switch
  }
  type Note struct{ ProjectID int64; Title, Body string }
  type Settings struct{ Done, Needs bool }
  func NewWatcher() *Watcher
  func (w *Watcher) Observe(now time.Time, snaps []Snapshot, set Settings, viewing func(projectID int64) bool) []Note
  const Quiet = 60 * time.Second; const Gather = 10 * time.Second
  ```

- [ ] **Step 1: Tests** (in `notify_test.go`, with a controlled `now`; `obs(w, t, snaps...)` helper):
  - `TestNoNotesAtStartup`: first observation with Needs [q:1] and Busy=false -> nothing; and after 2 min still nothing.
  - `TestFinishedAfterQuiet`: Busy+TaskWork (Done 0) at t0, Busy=false Done=3 at t0+5s; at t0+60s nothing; at t0+66s -> `{Title:"Meridian finished", Body:"3 tasks done"}`; later nothing.
  - `TestShortPauseIsNotFinished`: busy, idle 30 s, busy, idle 61 s -> a single notification, after the second pause.
  - `TestChatOnlyIsNotFinished`: Busy without TaskWork, Done unchanged -> idle 2 min -> nothing.
  - `TestWaitingForYou`: after work, stopped with Needs [q:1 already seen] -> `Title:"Meridian is waiting for you"`, `Body:"2 tasks done · 1 needs you"` (singular "needs", plural "need"); without finished tasks -> Body `"1 needs you"`.
  - `TestNeedsGathered`: new item q:2 at t, a:7 at t+4s -> at t+10s one notification `{Title:"Meridian needs you", Body:"2 new items"}`; a single item -> Body = Line.
  - `TestNeedsSameKeyOnce`: the same Key in successive observations -> a single notification; Key disappeared and reappeared -> new notification.
  - `TestWaitingSuppressedRightAfterNeeds`: "needs you" notification at t, the project becomes "finished" with Needs at t+5s -> only the needs notification (the waiting one is not sent if the project's last needs is within the last `Gather`).
  - `TestDisabledAndViewing`: Enabled=false or viewing(pid)=true -> no notification, but the state advances (after re-enabling the old notifications do not come); `Settings{Done:false}` stops only finished, `Needs:false` only needs.
- [ ] **Step 2:** `go test ./internal/notify` -> FAIL (undefined).
- [ ] **Step 3:** Implementation: per-project state `{seeded, working, sawWork, doneStart, idleSince, seen map[string]bool, pending []Item, pendingAt, lastNeeds}`. Projects missing from snaps are removed from the state. The finished body: "N task(s) done", " · M need(s) you"; without N and without M -> "The team stopped".
- [ ] **Step 4:** `go test -race ./internal/notify` -> PASS.
- [ ] **Step 5:** Commit `notify: watcher for finished projects and new Needs you items`.

### Task 2: Global + per-project settings (store, appprefs, API)

**Files:**
- Create: `internal/store/migrations/040_project_notify.sql` (`ALTER TABLE projects ADD COLUMN notify INTEGER NOT NULL DEFAULT 1;`)
- Modify: `internal/store/projects.go` (Project.Notify `json:"notify"`, projectCols/scan, `SetNotify(id int64, on bool) error` like SetFavorite; UpdateProject does NOT change it)
- Modify: `internal/appprefs/appprefs.go` (`NotifyDone, NotifyNeeds *bool` with omitempty; `func (p Prefs) Notify() (done, needs bool)` nil = true)
- Modify: `internal/web/server.go`, `internal/web/api_app_window.go` (or new file `api_notify.go`): `PUT /api/projects/{id}/notify {"on":bool}` -> 204; `PUT /api/app/notify {"done"?:bool,"needs"?:bool}` -> appState; GET /api/app has `notifyDone`, `notifyNeeds`.
- Test: `internal/store/projects_test.go`, `internal/appprefs/appprefs_test.go`, `internal/web/notify_test.go`

**Interfaces:** Produces `store.Project.Notify`, `(*Store).SetNotify`, `appprefs.Prefs.Notify()`.

- [ ] **Step 1: Tests:** a new project has Notify=true; SetNotify(false) is kept also after UpdateProject; Prefs without fields -> Notify() = (true,true); Save/Load with NotifyNeeds=false -> (true,false); API: PUT notify on a nonexistent project 404, `PUT /api/app/notify {"needs":false}` leaves done untouched.
- [ ] **Step 2:** run -> FAIL. **Step 3:** implementation. **Step 4:** `go test -race ./internal/store ./internal/appprefs ./internal/web` -> PASS.
- [ ] **Step 5:** Commit `Notifications: global and per-project switches`.

### Task 3: Snapshots and "viewing" (`internal/web`)

**Files:**
- Create: `internal/web/notify_source.go`, extend `internal/web/notify_test.go`

**Interfaces:**
- Consumes: `notify.Snapshot/Item` (Task 1), `Project.Notify` (Task 2).
- Produces:
  ```go
  func (s *Server) NotifySnapshots() ([]notify.Snapshot, error)
  func (s *Server) Viewing(projectID int64) bool            // a client focused on the project, reported in the last 45 s
  func (s *Server) NotifySettings() notify.Settings          // from appprefs (s.app nil = both on)
  ```
  `POST /api/app/viewing {"client":"<random id>","project":<id|0>,"focused":bool}` -> 204 (JSON required, like the other POSTs).
- Busy = `!p.Paused && (team.ProjectActive(pid) || any agent with status Queued)`; TaskWork = any agent with `ActiveTaskID != 0`; Done = `StatusDone` tasks.
- Needs = the same sources as `needsCount` in the UI, with Key and Line:
  questions `q:<id>` "<Agent> asks: <text, max 100>"; access `a:<id>` "<Agent> was denied <Tool>" / skill "<Agent> wanted the skill "x"" / command "<Agent> wants to run <prefix>"; blocked `s:<taskId>` "<T-N> is stuck"; agents `r:<id>` "<Lead> wants to add <name>"; work `w:<id>` "<Proiect> asks for work"; MCP `m:<id>` "<Agent> wants the MCP server <name>"; proposals `l:<id>` "<Agent> proposed <name> for the Library"; fill-ins `f:<taskId>` "<T-N> has steps for you"; account `c:<accountId>` "Claude account <name> failed".
- [ ] **Step 1: Tests:** a project with a question and an access request -> Needs with the keys `q:<id>`, `a:<id>` and the Lines above; a paused project with a Queued task -> Busy=false; Notify=false -> Enabled=false; Viewing: report focused on 3 -> true; the same client focused=false -> false; report older than 45 s (clock injected through `s.team.Now` / field `now`) -> false.
- [ ] **Step 2:** FAIL. **Step 3:** implementation (reuses `card()` and the existing view functions). **Step 4:** `go test -race ./internal/web` -> PASS.
- [ ] **Step 5:** Commit `Notifications: project snapshots and who is looking`.

### Task 4: UI (settings, per-project switch, the "viewing" report)

**Files:**
- Modify: `internal/web/static/js/app-settings.js` (two toggle rows under "Open HobStack in"/Autostart: "Notify me when a project finishes" — hint "When a project that was working stops for a minute."; "Notify me when something needs me" — hint "New questions, approvals and blocked tasks in Needs you.")
- Modify: the project form (the file with Edit project; "Notifications" switch, hint "System notifications for this project.", saved immediately through PUT /notify like the star)
- Modify: `internal/web/static/js/app.js` (the viewing report: random client id per page; sends on focus / blur / visibilitychange / hashchange and every 20 s while focused; the project from `#/p/<id>`; errors ignored)
- [ ] **Step 1:** implementation; **Step 2:** `node --check` on the changed files (.mjs).
- [ ] **Step 3:** Verification with headless Chrome on the test instance (port 7791): screenshot Settings > App and the project form; the switches change GET /api/app and `notify` on the project.
- [ ] **Step 4:** Commit `Notifications: settings and project switch in the UI`.

### Task 5: Sending per system + the loop (`cmd/hobstack`)

**Files:**
- Create: `cmd/hobstack/notify_darwin.go` (cgo; UNUserNotificationCenter when `bundlePath` ends in ".app" and a bundleIdentifier exists: asks for authorization once, delegate with willPresent = banner, didReceive = goNotifyClick(url); otherwise `osascript` with `on run argv` (the title and text as arguments, no escaping))
- Create: `cmd/hobstack/notify_windows.go` (balloon on the tray icon: NIM_MODIFY with NIF_INFO, szInfoTitle/szInfo, NIIF_USER/NIIF_INFO; click NIN_BALLOONUSERCLICK 0x405 on wmTray = opens the last URL; sent through PostMessage on the tray thread)
- Create: `cmd/hobstack/notify_linux.go` (`notify-send --app-name=HobStack -i <appicon> --action=open=Open --wait`; if it fails as an unknown option, without --action; missing = log once)
- Create: `cmd/hobstack/notify_other.go` (no-op for the rest)
- Modify: `cmd/hobstack/main.go` (after startTray: `go notifyLoop(ctx, webSrv, func(pid) { openProject(root, url, pid) })` every 5 s with `notify.NewWatcher()`); `openProject` = openUI on `url + "#/p/<id>"` (browser) or the window + navigation to the hash.
- Modify: `cmd/hobstack/window_darwin.go`, `window_windows.go`, `window_other.go`: `windowGo(hash string)` (macOS evaluateJavaScript `location.hash=`; Windows ExecuteScript on the window thread; otherwise nothing)

**Interfaces:**
- Consumes: `web.Server.NotifySnapshots/NotifySettings/Viewing`, `notify.Watcher`.
- Produces: `func sendNotification(title, body string, onClick func())` per platform.

- [ ] **Step 1:** test for the pure part of main: `notifyURL(base string, pid int64) string` -> `base+"#/p/<pid>"` (in `main_test.go`).
- [ ] **Step 2:** implementation; `go vet ./...`, `go build -race ./cmd/hobstack`, `GOOS=windows go build`, `GOOS=linux go build`, `GOOS=darwin GOARCH=arm64 go build`.
- [ ] **Step 3:** Verification on macOS with the test instance: a hidden `hs notify-test`? NO — verified through the test instance with a project and a question inserted in the DB: the notification appears (osascript, binary outside the bundle); screenshot.
- [ ] **Step 4:** Commit `Notifications: native senders and the loop`.

### Task 6: Documentation + final verification
- [ ] CLAUDE.md: the entry "Done (system notifications, spec ...)".
- [ ] `go test -race ./...`, vet, cross-build.
- [ ] Commit `CLAUDE.md: notifications`.
