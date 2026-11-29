package team

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"hobstack/internal/library"
	"hobstack/internal/runner"
	"hobstack/internal/store"
)

func TestRequestedSkills(t *testing.T) {
	sk := func(names ...string) []library.SkillInfo {
		out := []library.SkillInfo{}
		for _, n := range names {
			out = append(out, library.SkillInfo{Name: n})
		}
		return out
	}
	cases := []struct {
		name   string
		asks   []string
		skills []library.SkillInfo
		want   []string
	}{
		{"simplu", []string{"/review check this"}, sk("review"), []string{"hobstack-library:review"}},
		{"nume complet", []string{"/hobstack-library:review"}, sk("review"), []string{"hobstack-library:review"}},
		{"ordine, fara dubluri", []string{"/review a", "/deploy", "/review"}, sk("deploy", "review"),
			[]string{"hobstack-library:review", "hobstack-library:deploy"}},
		{"mai multe randuri", []string{"/review\nand also this"}, sk("review"), []string{"hobstack-library:review"}},
		{"necunoscut", []string{"/unknown x"}, sk("review"), nil},
		{"nu la inceput", []string{"please /review", "x\n/review"}, sk("review"), nil},
		{"litere mari", []string{"/Review"}, sk("review"), nil},
		{"fara skill-uri", []string{"/review"}, nil, nil},
	}
	for _, c := range cases {
		if got := requestedSkills(c.asks, c.skills); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, vrem %v", c.name, got, c.want)
		}
	}
}

// installSkill: a skill published and installed in the fixture project (Library wired to team).
func installSkill(t *testing.T, f *fixture, name string) {
	t.Helper()
	lib := library.New(filepath.Join(t.TempDir(), "library"), f.st)
	f.tm.SetLibrary(lib)
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: d\n---\nbody\n"), 0o644)
	it := store.LibraryItem{Kind: store.KindSkill, Name: name, Description: "d", Status: store.ItemProposed}
	if err := f.st.AddLibraryItem(&it); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := lib.CopyProposal(it.ID, src, []string{"SKILL.md"}); err != nil {
		t.Fatal(err)
	}
	v, err := lib.Publish(it.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.Install(f.p.ID, it.ID, v.ID); err != nil {
		t.Fatal(err)
	}
}

const askedTone = "The user asked for these skills in their message: hobstack-library:tone."

func TestChatSlashSkillInTurn(t *testing.T) {
	f := setup(t)
	installSkill(t, f, "tone")
	if _, err := f.tm.UserMessage(f.rook.ID, "/tone make the copy friendlier", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	if run := f.fs.last(t, f.rook); !strings.Contains(run.Prompt, askedTone) {
		t.Fatalf("lipseste cererea skill-ului:\n%s", run.Prompt)
	}
}

// only the user's messages ask for skills: an agent note that quotes "- User: /tone" does not
func TestAgentNoteDoesNotRequestSkill(t *testing.T) {
	f := setup(t)
	installSkill(t, f, "tone")
	f.tm.note(f.p.ID, f.rook.ID, "Lead says the user wrote:\n- User: /tone something", false)
	mustReconcile(t, f)
	if run := f.fs.last(t, f.rook); strings.Contains(run.Prompt, "The user asked for these skills") {
		t.Fatalf("nota agentului a cerut skill-ul:\n%s", run.Prompt)
	}
}

// with a new session on the task, the run on the task started from chat does not have the conversation: the skill request comes from "requested"
func TestTaskFromChatKeepsSkill(t *testing.T) {
	f := setup(t)
	f.taskSessions(t, true)
	installSkill(t, f, "tone")
	if _, err := f.tm.UserMessage(f.rook.ID, "/tone rewrite the Settings copy", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	chat := f.fs.last(t, f.rook)
	if _, err := f.tm.StartTask(f.caller(t, chat), "Settings copy", "Rewrite it.", ""); err != nil {
		t.Fatal(err)
	}
	f.fs.finish(chat.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-agent", Result: "started"})
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if run.ID == chat.ID || !strings.Contains(run.Prompt, askedTone) {
		t.Fatalf("run-ul pe task a pierdut skill-ul:\n%s", run.Prompt)
	}
}
