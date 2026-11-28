package team

import (
	"reflect"
	"testing"

	"hobstack/internal/library"
	"hobstack/internal/prompt"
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
		turn   string
		skills []library.SkillInfo
		want   []string
	}{
		{"simplu", "Notifications:\n- User: /review check this", sk("review"), []string{"hobstack-library:review"}},
		{"nume complet", "Notifications:\n- User: /hobstack-library:review", sk("review"), []string{"hobstack-library:review"}},
		{"ordine, fara dubluri", "Notifications:\n- User: /review a\n- User: /deploy\n- User: /review", sk("deploy", "review"),
			[]string{"hobstack-library:review", "hobstack-library:deploy"}},
		{"nota la sef", "Notifications:\n- User -> Atlas: /review x", sk("review"), nil},
		{"necunoscut", "Notifications:\n- User: /unknown x", sk("review"), nil},
		{"nu la inceput", "- User: please /review", sk("review"), nil},
		{"litere mari", "- User: /Review", sk("review"), nil},
		{"fara skill-uri", "- User: /review", nil, nil},
	}
	for _, c := range cases {
		if got := requestedSkills(c.turn, c.skills); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, vrem %v", c.name, got, c.want)
		}
	}
}

// formatul real al turei: texts pune "User: ", NotifyTurn face lista cu "- "
func TestRequestedSkillsNotifyTurn(t *testing.T) {
	turn := prompt.NotifyTurn(prompt.TurnContext{}, []string{"User: /review look at T-3"}, "")
	got := requestedSkills(turn, []library.SkillInfo{{Name: "review"}})
	if !reflect.DeepEqual(got, []string{"hobstack-library:review"}) {
		t.Fatalf("tura %q: got %v", turn, got)
	}
}
