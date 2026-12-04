# Floating Button Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A draggable, always-on-top round HobStack button on the macOS desktop that opens HobStack on click, switched on from Settings > App.

**Architecture:** The preference and the saved position live in app.json (internal/appprefs). The placement rule is pure Go in cmd/hobstack (tested on every platform); the NSPanel and its mouse handling are Objective-C in a darwin+cgo file next to the menu bar. The web server only stores the switch and calls an Apply hook set by main.

**Tech Stack:** Go 1.x, cgo + Cocoa (Objective-C, ARC), vanilla JS.

**Spec:** docs/superpowers/specs/2026-12-03-hobstack-floating-button-design.md

## Global Constraints

- Button size 48 pt; click threshold: a press that moves less than 4 pt is a click; default corner 24 pt from the bottom-right edges of the main screen's visible frame.
- Off by default (`floating` missing in app.json = off). Applied at once, no restart.
- Only on darwin && cgo; elsewhere `floatingSupported` is false and the setting is not shown.
- Everything in English (UI text, comments, commit messages). `go vet ./...` must pass; JS checked with `node --check` on a .mjs copy; cross-compile `GOOS=windows go build ./cmd/hobstack` and `GOOS=linux go build ./cmd/hobstack` must pass.
- UI label: "Floating button on the desktop", hint: "A round HobStack button above all windows; click it to open HobStack, drag it to move it."

## Review Focus

- A saved position on a monitor that is no longer connected: the button must come back to the default corner, not off-screen.
- Turning the switch off while the button is shown: the panel must disappear at once (and on again: reappear at the saved position).
- A drag that ends where it started (< 4 pt): counted as a click, not a move; a real drag must not also open HobStack.
- The click must not activate HobStack before openUI (non-activating panel): the user's current app keeps focus until the window shows.
- Cross-compile on Windows / Linux: the non-darwin stubs must provide every symbol main.go uses.

---

### Task 1: Preference and position in appprefs

**Files:**
- Modify: `internal/appprefs/appprefs.go`
- Test: `internal/appprefs/appprefs_test.go`

**Interfaces:**
- Produces: `type Point struct { X, Y float64 }` (json `x`, `y`); `Prefs.Floating *bool` (json `floating,omitempty`); `Prefs.FloatPos *Point` (json `floatPos,omitempty`); `func (p Prefs) FloatingOn() bool` (nil = false).

- [ ] **Step 1: Write the failing test** `TestFloatingPrefs`: `Load` of an empty root → `FloatingOn() == false`, `FloatPos == nil`; `Update` setting `Floating = &true` and `FloatPos = &Point{X: 100, Y: 200}` → `Load` returns `FloatingOn() == true` and `*FloatPos == Point{100, 200}`.
- [ ] **Step 2: Run** `go test ./internal/appprefs -run TestFloatingPrefs` — Expected: FAIL (undefined: Point / FloatingOn).
- [ ] **Step 3: Implement** the fields, `Point` and `FloatingOn` in appprefs.go.
- [ ] **Step 4: Run** the same command — Expected: PASS.
- [ ] **Step 5: Commit** `appprefs: floating button switch and position`.

### Task 2: Placement rule

**Files:**
- Create: `cmd/hobstack/floating_logic.go` (no build tag)
- Test: `cmd/hobstack/floating_logic_test.go`

**Interfaces:**
- Consumes: `appprefs.Point`.
- Produces: `type rect struct{ X, Y, W, H float64 }`; `const floatSize = 48.0`, `floatMargin = 24.0`; `func floatOrigin(saved *appprefs.Point, screens []rect) appprefs.Point` — screens are visible frames, screens[0] the main screen; returns the saved origin when the whole 48x48 square fits inside one of the screens, otherwise `{X: s0.X + s0.W - floatSize - floatMargin, Y: s0.Y + floatMargin}`; with no screens returns `{0, 0}`.

- [ ] **Step 1: Write the failing test** `TestFloatOrigin` (table): nil saved, screen `{0,0,1440,875}` → `{1368, 24}`; saved `{100,200}` on that screen → `{100,200}`; saved `{2000,200}` with screens `{0,0,1440,875}` and `{1440,0,1920,1050}` → `{2000,200}`; saved `{3000,200}` (off every screen) → `{1368,24}`; saved `{1420,200}` (square crosses the right edge) → `{1368,24}`; no screens → `{0,0}`.
- [ ] **Step 2: Run** `go test ./cmd/hobstack -run TestFloatOrigin` — Expected: FAIL (undefined: floatOrigin).
- [ ] **Step 3: Implement** `floatOrigin`.
- [ ] **Step 4: Run** the same command — Expected: PASS.
- [ ] **Step 5: Commit** `floating button: placement rule`.

### Task 3: Settings API

**Files:**
- Create: `internal/web/api_app_floating.go`
- Modify: `internal/web/api_app.go` (appState), `internal/web/server.go` (route + `floating *FloatingButton` field)
- Test: `internal/web/app_floating_test.go`

**Interfaces:**
- Consumes: `appprefs.Prefs.Floating`, `FloatingOn`.
- Produces: `type FloatingButton struct { Supported bool; Apply func(on bool) }`; `func (s *Server) SetFloating(f FloatingButton)`; GET /api/app adds `floating` (bool) and `floatingSupported` (bool); `PUT /api/app/floating` body `{"on": bool}` → saves `Floating`, calls `Apply(on)`, returns 200 with appState; 409 "floating button is not available" when not set or not Supported; 503 without SetApp (as the other /api/app routes).

- [ ] **Step 1: Write the failing tests** (use `appEnv` / `appState` from app_window_test.go): `TestAppFloatingDefault` — `floating == false`, `floatingSupported == false`; `TestAppFloatingUnsupported` — PUT `{on:true}` → 409; `TestAppFloatingToggle` — `SetFloating` with a recording Apply, PUT `{on:true}` → 200, state `floating == true`, Apply got `true`; PUT `{on:false}` → Apply got `false`, `floating == false`.
- [ ] **Step 2: Run** `go test ./internal/web -run TestAppFloating` — Expected: FAIL (undefined: SetFloating / 404).
- [ ] **Step 3: Implement** the type, SetFloating, appState fields, handler and route.
- [ ] **Step 4: Run** the same command — Expected: PASS.
- [ ] **Step 5: Commit** `web: floating button switch in /api/app`.

### Task 4: The panel (macOS) and wiring

**Files:**
- Create: `cmd/hobstack/floating_darwin.go` (`//go:build darwin && cgo`), `cmd/hobstack/floating_exports_darwin.go` (the //export functions, as menubar_exports_darwin.go), `cmd/hobstack/floating_other.go` (`//go:build !(darwin && cgo)`)
- Modify: `cmd/hobstack/main.go` (after `startTray`)

**Interfaces:**
- Consumes: `floatOrigin`, `floatSize`, `rect` (Task 2); `appprefs.Update`, `FloatPos`, `FloatingOn` (Task 1); `web.FloatingButton`, `SetFloating` (Task 3).
- Produces: `func floatingSupported() bool`; `func setFloatingHooks(root string, open func())`; `func showFloating(on bool)`.

- [ ] **Step 1: Objective-C** in floating_darwin.go's preamble: an `NSPanel` subclass (`styleMask` borderless | nonactivatingPanel, `canBecomeKeyWindow` NO, level `NSStatusWindowLevel`, `collectionBehavior` canJoinAllSpaces | fullScreenAuxiliary | stationary, clear background, `hasShadow` YES); a content view drawing the embedded appicon.png in a 48 pt circle; `mouseDown` records the start point, `mouseDragged` moves the panel by the delta (`setFrameOrigin`), `mouseUp`: total move < 4 pt → `goFloatClick()`, otherwise `goFloatMoved(x, y)` with the panel origin. `hsFloatScreens(double *out, int max)` writes the visible frames (main screen first) and returns the count; `hsFloatShow(x, y, png, len)` / `hsFloatHide()` dispatch to the main queue and create the panel once.
- [ ] **Step 2: Go side**: `showFloating(true)` reads `appprefs.Load(root).FloatPos`, the screens via `hsFloatScreens` (max 8), calls `floatOrigin` and `hsFloatShow`; `showFloating(false)` → `hsFloatHide`. `goFloatClick` runs the open hook in a goroutine; `goFloatMoved` saves `FloatPos` with `appprefs.Update` in a goroutine. floating_other.go: `floatingSupported` false, the other two no-ops.
- [ ] **Step 3: main.go**: after `startTray`, `setFloatingHooks(paths.Root, func() { openUI(paths.Root, url) })`; `webSrv.SetFloating(web.FloatingButton{Supported: floatingSupported(), Apply: showFloating})`; `if floatingSupported() && appprefs.Load(paths.Root).FloatingOn() { showFloating(true) }`.
- [ ] **Step 4: Verify** — Run: `go vet ./... && go build ./cmd/hobstack && GOOS=windows go build -o /dev/null ./cmd/hobstack && GOOS=linux go build -o /dev/null ./cmd/hobstack && go test ./cmd/hobstack` — Expected: no output errors, tests PASS.
- [ ] **Step 5: Manual check on a scratch instance** (HOME in the scratchpad, port 7793, never the user's main instance): `curl -X PUT -d '{"on":true}' http://127.0.0.1:7793/api/app/floating`, screenshot with `screencapture -x` showing the button at the bottom-right; PUT `{"on":false}` → gone in the next screenshot.
- [ ] **Step 6: Commit** `floating button: always-on-top HobStack button on macOS`.

### Task 5: Settings > App switch and docs

**Files:**
- Modify: `internal/web/static/js/app-settings.js`, `CLAUDE.md`

**Interfaces:**
- Consumes: GET /api/app `floating`, `floatingSupported`; `PUT /api/app/floating {on}`.

- [ ] **Step 1: UI**: a `setFloating(on)` like `setNotify` and a `toggle-row` switch with the label and hint from Global Constraints, placed after the "Open HobStack in" group, only when `st.floatingSupported`.
- [ ] **Step 2: Verify** — Run: `cp internal/web/static/js/app-settings.js "$TMPDIR/as.mjs" && node --check "$TMPDIR/as.mjs" && node --test scripts/jstest/*.test.mjs` — Expected: OK, all pass. Screenshot Settings > App on the scratch instance via CDP showing the switch; clicking it shows the button (screencapture).
- [ ] **Step 3: CLAUDE.md**: a "Done (floating button, spec in docs/superpowers/specs/2026-12-03-hobstack-floating-button-design.md)" paragraph: what it is, app.json keys, the route, macOS only.
- [ ] **Step 4: Commit** `ui: floating button switch in Settings > App`.
