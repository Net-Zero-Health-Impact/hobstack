package team

import (
	"regexp"
	"strings"

	"hobstack/internal/library"
	"hobstack/internal/store"
)

// skillAsk: un mesaj al utilizatorului care incepe cu "/<nume>" (primul cuvant).
var skillAsk = regexp.MustCompile(`^/(\S+)`)

// requestedSkills: skill-urile proiectului chemate cu "/" la inceputul mesajelor utilizatorului (asks = textele
// lor), ca nume complete ("hobstack-library:x"), in ordinea primei aparitii, fara dubluri. Un "/x" care nu e
// skill pornit e ignorat.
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

// userAsks: textele mesajelor scrise de utilizator dintre notele unui run (doar ele pot cere skill-uri;
// notele agentilor si ale HobStack nu, chiar daca citeaza un "/x").
func userAsks(msgs []store.Message) []string {
	var out []string
	for _, m := range msgs {
		if m.Author == store.AuthorUser {
			out = append(out, m.Text)
		}
	}
	return out
}
