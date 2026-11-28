package team

import (
	"regexp"
	"strings"

	"hobstack/internal/library"
)

// skillAsk: un mesaj al utilizatorului care incepe cu "/<nume>", asa cum apare in tura
// (team.texts pune "User: ", prompt.bullets pune "- "). Nota trimisa sefului ("User -> X:") nu se potriveste.
var skillAsk = regexp.MustCompile(`(?m)^- User: /(\S+)`)

// requestedSkills: skill-urile proiectului chemate cu "/" in mesajele utilizatorului din tura, ca nume complete
// ("hobstack-library:x"), in ordinea primei aparitii, fara dubluri. Un "/x" care nu e skill pornit e ignorat.
func requestedSkills(turn string, skills []library.SkillInfo) []string {
	have := make(map[string]bool, len(skills))
	for _, s := range skills {
		have[s.Name] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, m := range skillAsk.FindAllStringSubmatch(turn, -1) {
		name := strings.TrimPrefix(m[1], library.PluginName+":")
		if !have[name] || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, library.PluginName+":"+name)
	}
	return out
}
