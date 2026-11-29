package library

import (
	"reflect"
	"testing"
)

// the skills from the plugin: only those turned on in the project, sorted, and on the cached build
func TestBuildSkills(t *testing.T) {
	st, lib, src := newEnv(t)
	p := project(t, st)
	zeta, _ := publishDefSkill(t, st, lib, src, "zeta")
	alpha, _ := publishDefSkill(t, st, lib, src, "alpha")
	off, offV := publishDefSkill(t, st, lib, src, "off")
	for _, it := range []int64{zeta.ID, alpha.ID, off.ID} {
		if err := st.SetLibraryDefault(it, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.DisableInstall(p.ID, off.ID, offV.ID); err != nil {
		t.Fatal(err)
	}
	want := []SkillInfo{{Name: "alpha", Description: alpha.Description}, {Name: "zeta", Description: zeta.Description}}
	for i := 0; i < 2; i++ { // the second build comes from the cache (unchanged hash)
		b, err := lib.Build(p.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(b.Skills, want) {
			t.Fatalf("build %d: skills = %+v, vrem %+v", i+1, b.Skills, want)
		}
	}
}

func TestRequestedLine(t *testing.T) {
	got := RequestedLine([]string{"hobstack-library:a", "hobstack-library:b"})
	want := "The user asked for these skills in their message: hobstack-library:a, hobstack-library:b. Load each with the Skill tool, unless it is already loaded in this conversation, and follow it for that message."
	if got != want {
		t.Fatalf("got %q", got)
	}
}
