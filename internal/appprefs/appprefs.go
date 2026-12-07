// Package appprefs holds the application's preferences that are not in the database: where HobStack opens
// (own window or browser) and the window's size / position / zoom. The file is <date>/app.json.
package appprefs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	OpenWindow  = "window"  // own window (default)
	OpenBrowser = "browser" // a tab in the default browser
)

// Frame: the window's position and size, in screen points (macOS: origin bottom-left).
type Frame struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

type Prefs struct {
	OpenIn string  `json:"openIn"`
	Frame  *Frame  `json:"window,omitempty"`
	Zoom   float64 `json:"zoom,omitempty"` // 0 = 1.0
	// system notifications (Settings > App); nil = on
	NotifyDone  *bool `json:"notifyDone,omitempty"`
	NotifyNeeds *bool `json:"notifyNeeds,omitempty"`
	// the floating button on the desktop (Settings > App, macOS); nil = off
	Floating *bool  `json:"floating,omitempty"`
	FloatPos *Point `json:"floatPos,omitempty"` // the button's origin, set by dragging it

	// updates (Settings > Updates): install new versions by themselves when no agent works; nil = off
	AutoUpdate *bool `json:"autoUpdate,omitempty"`
	// SkipVersion: "Skip this version" (without "v"); neither the window nor the automatic update offers it
	SkipVersion string `json:"skipVersion,omitempty"`
	// AutoUpdated: the last automatic update, shown in Settings after the restart
	AutoUpdated *Updated `json:"autoUpdated,omitempty"`
}

// Updated: an automatic update from one version to another.
type Updated struct {
	From string    `json:"from"`
	To   string    `json:"to"`
	At   time.Time `json:"at"`
}

// AutoUpdateOn: new versions install by themselves; missing = off.
func (p Prefs) AutoUpdateOn() bool { return p.AutoUpdate != nil && *p.AutoUpdate }

// Point: a position in screen points (macOS: origin bottom-left).
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// FloatingOn: the floating button is shown; missing = off.
func (p Prefs) FloatingOn() bool { return p.Floating != nil && *p.Floating }

// Notify: "a project finished" and "something needs you"; missing = on.
func (p Prefs) Notify() (done, needs bool) {
	return p.NotifyDone == nil || *p.NotifyDone, p.NotifyNeeds == nil || *p.NotifyNeeds
}

var mu sync.Mutex // Update: read + write without two changes overwriting each other

func file(root string) string { return filepath.Join(root, "app.json") }

// Load does not fail: missing, corrupt file or with unknown values = the default values (window).
// A corrupt preference must not stop the startup.
func Load(root string) Prefs {
	var p Prefs
	if raw, err := os.ReadFile(file(root)); err == nil {
		if json.Unmarshal(raw, &p) != nil {
			p = Prefs{}
		}
	}
	if p.OpenIn != OpenBrowser {
		p.OpenIn = OpenWindow
	}
	return p
}

// Save writes atomically: temporary file in the same folder + rename.
func Save(root string, p Prefs) error {
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(root, "app.json.tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	os.Chmod(tmp.Name(), 0o644)
	if err := os.Rename(tmp.Name(), file(root)); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}

// Update reads, changes through fn and saves, under a common lock.
func Update(root string, fn func(*Prefs)) error {
	mu.Lock()
	defer mu.Unlock()
	p := Load(root)
	fn(&p)
	return Save(root, p)
}
