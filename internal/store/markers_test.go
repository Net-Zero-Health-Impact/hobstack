package store

import (
	"slices"
	"testing"
)

func edit(hunks ...Hunk) TaskChange { return TaskChange{Kind: "edit", Patch: hunks} }

func TestFileMarkersCreate(t *testing.T) {
	m, ok := FileMarkers([]TaskChange{{Kind: "create", Patch: []Hunk{{0, 0, 1, 3, []string{"+a", "+b", "+c"}}}}})
	if !ok || !slices.Equal(m.Added, []int{1, 2, 3}) || len(m.Modified) != 0 || len(m.Deleted) != 0 {
		t.Fatalf("%+v %v", m, ok)
	}
}

func TestFileMarkersReplaceAndDelete(t *testing.T) {
	// line 2 replaced, line 5 deleted (6-line file)
	m, ok := FileMarkers([]TaskChange{edit(
		Hunk{1, 3, 1, 3, []string{" one", "-two", "+TWO", " three"}},
		Hunk{4, 3, 4, 2, []string{" four", "-five", " six"}},
	)})
	if !ok || !slices.Equal(m.Modified, []int{2}) || !slices.Equal(m.Deleted, []int{5}) || len(m.Added) != 0 {
		t.Fatalf("%+v", m)
	}
}

// the second edit adds two lines above: the first one's marker moves down by 2
func TestFileMarkersShift(t *testing.T) {
	m, _ := FileMarkers([]TaskChange{
		edit(Hunk{9, 3, 9, 3, []string{" a", "-b", "+B", " c"}}),   // line 10 modified
		edit(Hunk{1, 1, 1, 3, []string{" top", "+new1", "+new2"}}), // two new lines after line 1
	})
	if !slices.Equal(m.Added, []int{2, 3}) || !slices.Equal(m.Modified, []int{12}) {
		t.Fatalf("%+v", m)
	}
}

// a line added, then edited again: it stays "added"
func TestFileMarkersAddedThenEdited(t *testing.T) {
	m, _ := FileMarkers([]TaskChange{
		edit(Hunk{1, 1, 1, 2, []string{" a", "+b"}}),
		edit(Hunk{1, 2, 1, 2, []string{" a", "-b", "+b2"}}),
	})
	if !slices.Equal(m.Added, []int{2}) || len(m.Modified) != 0 {
		t.Fatalf("%+v", m)
	}
}

func TestFileMarkersNotExact(t *testing.T) {
	// without line numbers (fallback without structuredPatch) or truncated: no markers
	for _, c := range []TaskChange{
		{Kind: "edit", Patch: []Hunk{{0, 0, 0, 0, []string{"-x", "+y"}}}},
		{Kind: "edit", Truncated: true, Patch: []Hunk{{1, 1, 1, 1, []string{"-x", "+y"}}}},
		{Kind: "update"}, // Write over an existing file, without hunks
	} {
		if m, ok := FileMarkers([]TaskChange{c}); ok || len(m.Added)+len(m.Modified)+len(m.Deleted) != 0 {
			t.Fatalf("%+v: %+v %v", c, m, ok)
		}
	}
}

// jsdiff (structuredPatch, what Claude returns): at OldLines == 0, OldStart is the line BEFORE which the new lines come
func TestFileMarkersPureInsert(t *testing.T) {
	// empty file -> two lines
	if m, _ := FileMarkers([]TaskChange{edit(Hunk{1, 0, 1, 2, []string{"+x", "+y"}})}); !slices.Equal(m.Added, []int{1, 2}) {
		t.Fatalf("fisier gol: %+v", m)
	}
	// insert after line 3, without context
	if m, _ := FileMarkers([]TaskChange{edit(Hunk{4, 0, 4, 1, []string{"+z"}})}); !slices.Equal(m.Added, []int{4}) {
		t.Fatalf("insert: %+v", m)
	}
}
