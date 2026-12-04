package main

import (
	"testing"

	"hobstack/internal/appprefs"
)

func TestFloatOrigin(t *testing.T) {
	primary := rect{0, 0, 1440, 875}
	second := rect{1440, 0, 1920, 1050}
	pt := func(x, y float64) *appprefs.Point { return &appprefs.Point{X: x, Y: y} }
	cases := []struct {
		name    string
		saved   *appprefs.Point
		screens []rect
		want    appprefs.Point
	}{
		{"default corner", nil, []rect{primary}, appprefs.Point{X: 1368, Y: 24}},
		{"saved kept", pt(100, 200), []rect{primary}, appprefs.Point{X: 100, Y: 200}},
		{"saved on second screen", pt(2000, 200), []rect{primary, second}, appprefs.Point{X: 2000, Y: 200}},
		{"saved off every screen", pt(4000, 200), []rect{primary, second}, appprefs.Point{X: 1368, Y: 24}},
		{"square crosses the edge", pt(1420, 200), []rect{primary}, appprefs.Point{X: 1368, Y: 24}},
		{"no screens", nil, nil, appprefs.Point{}},
	}
	for _, c := range cases {
		if got := floatOrigin(c.saved, c.screens); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
