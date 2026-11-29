package team

import (
	"regexp"
	"strings"

	"hobstack/internal/library"
	"hobstack/internal/store"
)

// skillAsk: a user message that starts with "/<name>" (the first word).
var skillAsk = regexp.MustCompile(`^/(\S+)`)

// requestedSkills: the project's skills called with "/" at the start of the user's messages (asks = their
// texts), as full names ("hobstack-library:x"), in order of first appearance, without duplicates. A "/x" that is not an
// enabled skill is ignored.
func requestedSkills(asks []string, skills []library.SkillInfo) []string {
	have := make(map[string]bool, len(skills))
	for _, s := range skills {
		have[s.Name] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, text := range asks {
		m := skillAsk.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		name := strings.TrimPrefix(m[1], library.PluginName+":")
		if !have[name] || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, library.PluginName+":"+name)
	}
	return out
}

// userAsks: the texts of the messages written by the user among a run's notes (only they can request skills;
// the notes from agents and HobStack cannot, even if they quote a "/x").
func userAsks(msgs []store.Message) []string {
	var out []string
	for _, m := range msgs {
		if m.Author == store.AuthorUser {
			out = append(out, m.Text)
		}
	}
	return out
}
