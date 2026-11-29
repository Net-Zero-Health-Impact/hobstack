package main

import (
	"math"
	"strings"
	"testing"

	"hobstack/internal/appprefs"
)

func yes(winRect) bool { return true }
func no(winRect) bool  { return false }

func TestWindowRectDefault(t *testing.T) {
	got := windowRect(nil, winRect{0, 0, 1920, 1040}, 1, yes)
	if want := (winRect{260, 70, 1400, 900}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestWindowRectScaledAndClamped(t *testing.T) {
	// 1400x900 at 150% does not fit on 1280x680: it takes the whole work area
	got := windowRect(nil, winRect{0, 0, 1280, 680}, 1.5, yes)
	if want := (winRect{0, 0, 1280, 680}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	// the work area moved (activity bar on top / another monitor)
	got = windowRect(nil, winRect{100, 40, 2000, 1000}, 1, yes)
	if want := (winRect{400, 90, 1400, 900}); got != want {
		t.Fatalf("offset: got %+v, want %+v", got, want)
	}
}

func TestWindowRectSaved(t *testing.T) {
	saved := &appprefs.Frame{X: 100, Y: 100, W: 800, H: 600}
	got := windowRect(saved, winRect{0, 0, 1920, 1040}, 1, yes)
	if want := (winRect{100, 100, 800, 600}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestWindowRectSavedOffScreen(t *testing.T) {
	saved := &appprefs.Frame{X: 3000, Y: 100, W: 800, H: 600} // the second monitor is gone
	got := windowRect(saved, winRect{0, 0, 1920, 1040}, 1, no)
	if want := (winRect{260, 70, 1400, 900}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestWindowRectSavedTooSmall(t *testing.T) {
	saved := &appprefs.Frame{X: 10, Y: 10, W: 300, H: 200}
	got := windowRect(saved, winRect{0, 0, 1920, 1040}, 1, yes)
	if want := (winRect{260, 70, 1400, 900}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestClampZoom(t *testing.T) {
	for in, want := range map[float64]float64{0: 1, 0.2: 0.5, 7: 3, 1.25: 1.25, -1: 1} {
		if got := clampZoom(in); got != want {
			t.Errorf("clampZoom(%v) = %v, want %v", in, got, want)
		}
	}
	if got := clampZoom(math.NaN()); got != 1 {
		t.Errorf("NaN -> %v", got)
	}
}

// Windows scale (100% / 125% / 150% / 175% / 200%) = DPI / 96; missing DPI = 1
func TestScaleFromDPI(t *testing.T) {
	for dpi, want := range map[uint32]float64{0: 1, 96: 1, 120: 1.25, 144: 1.5, 168: 1.75, 192: 2} {
		if got := scaleFromDPI(dpi); got != want {
			t.Errorf("scaleFromDPI(%d) = %v, want %v", dpi, got, want)
		}
	}
	// window at 150%: the default size in physical pixels = 1400x900 CSS x 1.5 (the page gets the same scale)
	if got := windowRect(nil, winRect{0, 0, 3000, 2000}, scaleFromDPI(144), yes); got.W != 2100 || got.H != 1350 {
		t.Errorf("windowRect at 144 DPI = %+v, want 2100x1350", got)
	}
}

func TestParseBridge(t *testing.T) {
	const origin = "http://127.0.0.1:7777"
	long := strings.Repeat("ă", 250)
	cases := []struct {
		raw, action, arg string
	}{
		{`{"type":"open","url":"https://github.com/x/y"}`, "open", "https://github.com/x/y"},
		{`{"type":"open","url":"mailto:a@b.c"}`, "open", "mailto:a@b.c"},
		{`{"type":"open","url":"http://127.0.0.1:7777/#/settings"}`, "", ""}, // our own page: not in the browser
		// the app's files (target=_blank on /api/files/N): in the browser, as on macOS
		{`{"type":"open","url":"http://127.0.0.1:7777/api/files/3"}`, "open", "http://127.0.0.1:7777/api/files/3"},
		{`{"type":"open","url":"http://127.0.0.1:7777/apix"}`, "", ""},
		// the address reaches rundll32: re-escaped, without raw quotes / spaces
		{`{"type":"open","url":"https://x.com/a b\" c"}`, "open", "https://x.com/a%20b%22%20c"},
		{`{"type":"open","url":"mailto:a@b.c\" x"}`, "", ""},
		{`{"type":"open","url":"javascript:alert(1)"}`, "", ""},
		{`{"type":"open","url":"file:///C:/Windows/notepad.exe"}`, "", ""},
		{`{"type":"open","url":"https://"}`, "", ""},
		{`{"type":"title","title":"  Board · HobStack  "}`, "title", "Board · HobStack"},
		{`{"type":"title","title":"` + long + `"}`, "title", strings.Repeat("ă", 200)},
		{`{"type":"other"}`, "", ""},
		{`not json`, "", ""},
	}
	for _, c := range cases {
		action, arg := parseBridge(c.raw, origin)
		if action != c.action || arg != c.arg {
			t.Errorf("parseBridge(%s) = %q, %q; want %q, %q", c.raw, action, arg, c.action, c.arg)
		}
	}
}

func TestWindowHash(t *testing.T) {
	for in, want := range map[string]string{
		"http://127.0.0.1:7777/#/p/3":        "#/p/3",
		"http://127.0.0.1:7777/":             "",
		"http://127.0.0.1:7777/#":            "",
		"http://127.0.0.1:7777/#/p/3';x()//": "",
		"http://127.0.0.1:7777/#p":           "",
	} {
		if got := windowHash(in); got != want {
			t.Errorf("%q: %q, vreau %q", in, got, want)
		}
	}
	if got := notifyURL("http://127.0.0.1:7777/", 12); got != "http://127.0.0.1:7777/#/p/12" {
		t.Fatalf("notifyURL: %q", got)
	}
}
