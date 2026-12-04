package main

import "hobstack/internal/appprefs"

// rect: a screen's visible frame in points (macOS: origin bottom-left).
type rect struct{ X, Y, W, H float64 }

const (
	floatSize   = 48.0 // the floating button's side
	floatMargin = 24.0 // the default corner's distance from the screen's edges
)

// floatOrigin picks where the floating button goes: the saved origin while the whole button fits on one of the
// screens (a monitor may have been unplugged since), otherwise the bottom-right corner of the main screen
// (screens[0]). With no screens it returns {0, 0}.
func floatOrigin(saved *appprefs.Point, screens []rect) appprefs.Point {
	if len(screens) == 0 {
		return appprefs.Point{}
	}
	if saved != nil {
		for _, s := range screens {
			if saved.X >= s.X && saved.Y >= s.Y && saved.X+floatSize <= s.X+s.W && saved.Y+floatSize <= s.Y+s.H {
				return *saved
			}
		}
	}
	s := screens[0]
	return appprefs.Point{X: s.X + s.W - floatSize - floatMargin, Y: s.Y + floatMargin}
}
