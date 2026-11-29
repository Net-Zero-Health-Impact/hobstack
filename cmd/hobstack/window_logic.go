package main

import (
	"encoding/json"
	"math"
	"net/url"
	"strings"

	"hobstack/internal/appprefs"
)

// Logic of the app's own window that does not depend on the platform (also tested on macOS): the size on opening, the zoom
// read from app.json and the messages sent by the page (Windows: window_shim.js).

// winRect: a rectangle in screen pixels (Windows: origin at top-left).
type winRect struct{ X, Y, W, H int }

const (
	defaultWinW = 1400 // size on first opening (before DPI scaling)
	defaultWinH = 900
	minWinW     = 400 // below this the saved size is no longer used
	minWinH     = 300
)

// windowRect: the saved size if it is big enough and visible on a monitor (onScreen), otherwise 1400x900
// scaled by the DPI, limited to the work area and centered in it.
func windowRect(saved *appprefs.Frame, work winRect, scale float64, onScreen func(winRect) bool) winRect {
	if saved != nil && saved.W >= minWinW && saved.H >= minWinH {
		r := winRect{int(saved.X), int(saved.Y), int(saved.W), int(saved.H)}
		if onScreen(r) {
			return r
		}
	}
	if scale <= 0 || math.IsNaN(scale) {
		scale = 1
	}
	w := min(int(math.Round(defaultWinW*scale)), work.W)
	h := min(int(math.Round(defaultWinH*scale)), work.H)
	return winRect{work.X + (work.W-w)/2, work.Y + (work.H-h)/2, w, h}
}

// scaleFromDPI: the window scale for a monitor DPI (96 = 100%, 120 = 125%, 144 = 150%, 192 = 200%). A missing
// DPI (0, e.g. GetDpiForWindow does not exist) means 1. The same scale reaches WebView2 (RasterizationScale), so
// the size in physical pixels = the CSS size x scale, as in Edge at the same Windows scale.
func scaleFromDPI(dpi uint32) float64 {
	if dpi == 0 {
		return 1
	}
	return float64(dpi) / 96
}

// clampZoom: the zoom from app.json (written by hand or by an old version) between 0.5 and 3; missing = 1.
func clampZoom(z float64) float64 {
	if z <= 0 || math.IsNaN(z) {
		return 1
	}
	return min(max(z, 0.5), 3)
}

// bridgeMsg: what the page sends through chrome.webview.postMessage (window_shim.js).
type bridgeMsg struct {
	Type  string `json:"type"`
	URL   string `json:"url"`
	Title string `json:"title"`
}

const maxTitleRunes = 200

// parseBridge decides what the window does with a message from the page: "open" = the address in the system browser, "title" =
// the window title, "" = nothing. In the browser only http/https to another origin work, the app's files (/api/...,
// opened with target=_blank, as on macOS) and mailto. The page is ours, but a markdown link can be anything:
// we do not open file:, javascript: or other schemes. The address ends up in rundll32's command line: we give it re-escaped.
func parseBridge(raw, origin string) (action, arg string) {
	var m bridgeMsg
	if json.Unmarshal([]byte(raw), &m) != nil {
		return "", ""
	}
	switch m.Type {
	case "open":
		u, err := url.Parse(m.URL)
		if err != nil {
			return "", ""
		}
		switch strings.ToLower(u.Scheme) {
		case "mailto":
			if strings.ContainsFunc(m.URL, func(r rune) bool { return r <= ' ' || r == '"' || r == 0x7f }) {
				return "", ""
			}
			return "open", m.URL
		case "http", "https":
			if u.Host == "" {
				return "", ""
			}
			if strings.EqualFold(u.Scheme+"://"+u.Host, origin) && !strings.HasPrefix(u.Path, "/api/") {
				return "", "" // an app page stays in the window
			}
			return "open", u.String()
		}
	case "title":
		t := []rune(strings.TrimSpace(m.Title))
		if len(t) > maxTitleRunes {
			t = t[:maxTitleRunes]
		}
		return "title", string(t)
	}
	return "", ""
}

// windowHash: the address fragment ("#/p/3") if it has only characters safe to put in a script
// (location.hash in the already open window); otherwise "".
func windowHash(rawURL string) string {
	i := strings.IndexByte(rawURL, '#')
	if i < 0 {
		return ""
	}
	h := rawURL[i:]
	if len(h) < 2 || len(h) > 200 || h[1] != '/' {
		return ""
	}
	for _, c := range h[1:] {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("/-_.", c)) {
			return ""
		}
	}
	return h
}
