# Floating button on the desktop (macOS)

## Why
The user keeps many windows on screen. The menu bar H is easy to miss; they want a round HobStack button that
floats over everything and brings HobStack to the front with one click, and that they can drag anywhere.

## Goals
- A small round button (48 pt) with the HobStack icon, above all windows, on every Space and over full-screen apps.
- Click = the same as "Open HobStack" in the menu bar (openUI: the window or the browser, as the preference says).
- Drag & drop moves it anywhere; the position is saved in app.json and kept across restarts. A press that moves less
  than 4 pt is a click, not a drag.
- A saved position that is no longer on any screen (monitor unplugged) falls back to the bottom-right corner of the
  main screen's visible area, 24 pt from the edges.
- Settings > App: "Floating button on the desktop", off by default; applied at once, no restart.
- It exists only while HobStack runs (it goes away with the process).

## Non-goals
- No status on the button (no badge, no color): the user asked for a launcher only.
- Windows / Linux: not now. The setting is shown only where the button is supported (macOS cgo build).

## Approaches
- **NSPanel in the existing Cocoa code (chosen).** A borderless, non-activating panel at the floating level, next to
  the menu bar code; it does not steal focus from the app the user is in.
- A button drawn inside the web page: cannot float over other apps. Rejected.
- Only the menu bar icon: already exists and is what the user finds insufficient. Rejected.

## Design
- appprefs: `Floating *bool` (`floating`, nil = off) and `FloatPos *Point` (`floatPos`, screen points, macOS origin
  bottom-left). `Prefs.FloatingOn()`.
- cmd/hobstack/floating_logic.go (all platforms, tested): `floatOrigin(saved *appprefs.Point, screens []rect, size)`
  picks the saved origin when the button fits in a screen's visible frame, otherwise the default corner of
  screens[0] (the main screen).
- cmd/hobstack/floating_darwin.go (darwin && cgo): the panel, drag / click handling in Objective-C, `goFloatClick`
  and `goFloatMoved(x, y)` exported back to Go (click = the open hook; moved = save floatPos).
  floating_other.go: not supported, no-ops.
- web: `SetFloating(FloatingButton{Supported, Apply func(on bool)})`; GET /api/app adds `floating` and
  `floatingSupported`; `PUT /api/app/floating {on}` saves and applies (409 when not supported).
- main.go: wires the hooks after startTray and shows the button at startup when the preference is on.
- UI: a switch in Settings > App, only when `floatingSupported`.

## Left to the builder
The exact icon asset (appicon.png is already embedded in cmd/hobstack), the panel's shadow, and the hover cursor.
