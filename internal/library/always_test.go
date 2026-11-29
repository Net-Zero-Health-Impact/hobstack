package library

import (
	"strings"
	"testing"
)

// alwaysLine: the "Always-on skills" line from build ("" if missing).
func alwaysLine(lines []string) string {
	for _, l := range lines {
		if strings.HasPrefix(l, "Always-on skills:") {
			return l
		}
	}
	return ""
}

func TestBuildAlwaysLoad(t *testing.T) {
	st, lib, src := newEnv(t)
	p := project(t, st)
	short, _ := publishDefSkill(t, st, lib, src, "short")
	publishDefSkill(t, st, lib, src, "other")
	for _, n := range []int64{short.ID} {
		if err := st.SetLibraryDefault(n, true); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := lib.Build(p.ID)
	if l := alwaysLine(b.TurnLines); l != "" {
		t.Fatalf("without the flag the line should not be there: %q", l)
	}
	// 	// the global flag
	if err := st.SetItemAlwaysLoad(short.ID, true); err != nil {
		t.Fatal(err)
	}
	b, _ = lib.Build(p.ID)
	if l := alwaysLine(b.TurnLines); !strings.Contains(l, "hobstack-library:short") || strings.Contains(l, "other") {
		t.Fatalf("wrong global line: %q", l)
	}
	// 	// the project turns it off
	off := false
	if err := st.SetProjectAlwaysLoad(p.ID, short.ID, &off); err != nil {
		t.Fatal(err)
	}
	b, _ = lib.Build(p.ID)
	if l := alwaysLine(b.TurnLines); l != "" {
		t.Fatalf("the project turned it off, but the line stayed: %q", l)
	}
	// 	// the project turns it on without a global flag; nil = back to global
	st.SetItemAlwaysLoad(short.ID, false)
	on := true
	st.SetProjectAlwaysLoad(p.ID, short.ID, &on)
	b, _ = lib.Build(p.ID)
	if !strings.Contains(alwaysLine(b.TurnLines), "hobstack-library:short") {
		t.Fatalf("the project choice was not applied: %v", b.TurnLines)
	}
	st.SetProjectAlwaysLoad(p.ID, short.ID, nil)
	b, _ = lib.Build(p.ID)
	if l := alwaysLine(b.TurnLines); l != "" {
		t.Fatalf("after removing the choice the global flag (off) should apply: %q", l)
	}
	// 	// a skill turned off in the project is not requested, even with the flag
	st.SetItemAlwaysLoad(short.ID, true)
	vs, _ := st.ListLibraryVersions(short.ID)
	st.DisableInstall(p.ID, short.ID, vs[0].ID)
	b, _ = lib.Build(p.ID)
	if l := alwaysLine(b.TurnLines); l != "" {
		t.Fatalf("skill turned off, but requested: %q", l)
	}
}
