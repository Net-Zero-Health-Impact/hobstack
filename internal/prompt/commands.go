package prompt

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"hobstack/internal/store"
)

// forbiddenPrefixChars: shell characters that would make the prefix something other than the start of a command.
const forbiddenPrefixChars = "&|;$`()<>*\"'\n\r\\{}[]?!#~"

// NormalizePrefix cleans the whitespace and validates a command prefix.
func NormalizePrefix(p string) (string, error) {
	if strings.ContainsAny(p, forbiddenPrefixChars) {
		return "", fmt.Errorf("%q: use only words separated by spaces (no & | ; $ ` ( ) < > * ? ! # ~ \\ { } [ ] or quotes)", strings.TrimSpace(p))
	}
	p = strings.Join(strings.Fields(p), " ")
	if p == "" {
		return "", errors.New("the command can't be empty")
	}
	if len([]rune(p)) > 80 {
		return "", fmt.Errorf("%q: at most 80 characters", p)
	}
	return p, nil
}

// ValidateRules normalizes the prefixes and rejects duplicates and unknown states.
func ValidateRules(rules []store.CommandRule) ([]store.CommandRule, error) {
	out := make([]store.CommandRule, 0, len(rules))
	seen := map[string]bool{}
	for _, r := range rules {
		p, err := NormalizePrefix(r.Prefix)
		if err != nil {
			return nil, err
		}
		if r.Mode != store.CmdAllow && r.Mode != store.CmdAsk && r.Mode != store.CmdBlock {
			return nil, fmt.Errorf("%q: the rule must be allow, ask or block", p)
		}
		if seen[p] {
			return nil, fmt.Errorf("%q appears twice", p)
		}
		seen[p] = true
		out = append(out, store.CommandRule{Prefix: p, Mode: r.Mode})
	}
	return out, nil
}

// EffectiveRules: the entries must already be normalized (all write paths go through ValidateRules).
// The global rules, with the project's rules on top (same prefix = the project's).
func EffectiveRules(global, project []store.CommandRule) []store.CommandRule {
	by := map[string]string{}
	for _, r := range global {
		by[r.Prefix] = r.Mode
	}
	for _, r := range project {
		by[r.Prefix] = r.Mode
	}
	out := make([]store.CommandRule, 0, len(by))
	for p, m := range by {
		out = append(out, store.CommandRule{Prefix: p, Mode: m})
	}
	slices.SortFunc(out, func(a, b store.CommandRule) int { return strings.Compare(a.Prefix, b.Prefix) })
	return out
}

// matchPart: the rule with the longest prefix for a single command (whole words).
func matchPart(cmd string, rules []store.CommandRule) (store.CommandRule, bool) {
	var best store.CommandRule
	found := false
	for _, r := range rules {
		if cmd == r.Prefix || strings.HasPrefix(cmd, r.Prefix+" ") {
			if !found || len(r.Prefix) > len(best.Prefix) {
				best, found = r, true
			}
		}
	}
	return best, found
}

// MatchCommand returns the state and the prefix of the rule that decides the command (Block > Ask > Allow across pieces);
// "", "" if no rule matches.
func MatchCommand(command string, rules []store.CommandRule) (mode, prefix string) {
	rank := map[string]int{store.CmdAllow: 1, store.CmdAsk: 2, store.CmdBlock: 3}
	for _, cmd := range splitCommand(command) {
		if r, ok := matchPart(cmd, rules); ok && rank[r.Mode] > rank[mode] {
			mode, prefix = r.Mode, r.Prefix
		}
	}
	return mode, prefix
}

// DenyingRule: the Ask/Block rule that actually denied the command (in claude any matching deny wins,
// even if a longer Allow also matches). Block > Ask, then the longest prefix; "", "" if there is none.
func DenyingRule(command string, rules []store.CommandRule) (mode, prefix string) {
	var deny []store.CommandRule
	for _, r := range rules {
		if r.Mode == store.CmdAsk || r.Mode == store.CmdBlock {
			deny = append(deny, r)
		}
	}
	rank := map[string]int{store.CmdAsk: 1, store.CmdBlock: 2}
	for _, cmd := range splitCommand(command) {
		r, ok := matchPart(cmd, deny)
		if !ok {
			continue
		}
		if rank[r.Mode] > rank[mode] || (r.Mode == mode && len(r.Prefix) > len(prefix)) {
			mode, prefix = r.Mode, r.Prefix
		}
	}
	return mode, prefix
}

// DenyPrefixes: the Ask and Block prefixes, sorted. A grant (Allow once) lifts only an Ask, never a Block.
func DenyPrefixes(rules []store.CommandRule, granted []string) []string {
	out := []string{}
	for _, r := range rules {
		if r.Mode == store.CmdBlock || (r.Mode == store.CmdAsk && !slices.Contains(granted, r.Prefix)) {
			out = append(out, r.Prefix)
		}
	}
	slices.Sort(out)
	return out
}

// BlockedPrefixes: the prefixes on Block (for the line in the prompt), sorted.
func BlockedPrefixes(rules []store.CommandRule) []string {
	out := []string{}
	for _, r := range rules {
		if r.Mode == store.CmdBlock {
			out = append(out, r.Prefix)
		}
	}
	slices.Sort(out)
	return out
}

// RuleWarnings: a longer Allow under a shorter Ask/Block cannot be honored (in claude deny wins).
func RuleWarnings(rules []store.CommandRule) []string {
	out := []string{}
	for _, a := range rules {
		if a.Mode != store.CmdAllow {
			continue
		}
		for _, d := range rules {
			if d.Mode != store.CmdAllow && strings.HasPrefix(a.Prefix, d.Prefix+" ") {
				out = append(out, fmt.Sprintf("%q can't be allowed while %q is %s: the shorter rule wins.", a.Prefix, d.Prefix, d.Mode))
			}
		}
	}
	return out
}

var envAssign = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=\S*$`)

// splitCommand cuts a Bash command into the simple commands in it (separators: & | ; newline ( ) ` and $( ),
// with normalized spaces and without the leading variable assignments (FOO=1 sudo x -> "sudo x").
func splitCommand(command string) []string {
	command = strings.ReplaceAll(command, "$(", ";")
	parts := strings.FieldsFunc(command, func(r rune) bool { return strings.ContainsRune("&|;\n\r()`", r) })
	out := []string{}
	for _, part := range parts {
		words := strings.Fields(part)
		for len(words) > 0 && envAssign.MatchString(words[0]) {
			words = words[1:]
		}
		if len(words) > 0 {
			out = append(out, strings.Join(words, " "))
		}
	}
	return out
}

// subcommandTools: tools where the second word is a subcommand (git stash, npm run...).
var subcommandTools = map[string]bool{
	"git": true, "npm": true, "npx": true, "pnpm": true, "yarn": true, "composer": true,
	"go": true, "docker": true, "cargo": true, "make": true, "kubectl": true,
}

var subcommandWord = regexp.MustCompile(`^[a-z][a-z0-9:-]*$`)

// wrapperCommands: commands that run other commands (interpreters, sudo, env...); approving them
// would equal the whole Shell (and would bypass the Block rules), so they get no prefix.
var wrapperCommands = map[string]bool{
	"bash": true, "sh": true, "zsh": true, "fish": true, "dash": true, "env": true, "xargs": true,
	"eval": true, "exec": true, "sudo": true, "su": true, "doas": true, "nohup": true, "timeout": true,
	"nice": true, "time": true, "command": true, "builtin": true, "watch": true, "php": true,
	"python": true, "python3": true, "python2": true, "node": true, "perl": true, "ruby": true,
	"deno": true, "bun": true, "osascript": true,
}

// readOnlyCommands: commands that claude allows by itself (also in a pipe), with no rules in allow
// (verified with claude 2.1.295 in dontAsk mode): they make no requests.
var readOnlyCommands = map[string]bool{
	"cd": true, "pwd": true, "ls": true, "cat": true, "head": true, "tail": true, "wc": true,
	"sort": true, "uniq": true, "grep": true, "echo": true, "find": true,
}

// CommandPrefix: the prefix you approve for a command (one piece, without && / |):
// the first word, plus the subcommand for tools with subcommands ("git stash", "php artisan migrate").
// "" = it cannot be approved as a prefix (too broad): an interpreter / wrapper, or a tool with
// subcommands where a flag is in the place of the subcommand ("git -C dir ..." would mean all of git).
func CommandPrefix(cmd string) string {
	words := strings.Fields(cmd)
	if len(words) == 0 {
		return ""
	}
	n := 1
	switch {
	case words[0] == "php" && len(words) > 1 && words[1] == "artisan":
		n = 2
	case wrapperCommands[words[0]]:
		return ""
	case !subcommandTools[words[0]]:
		return words[0]
	}
	if len(words) > n {
		if !subcommandWord.MatchString(words[n]) {
			return ""
		}
		n++
	}
	return strings.Join(words[:n], " ")
}

// BashAllowed says whether a piece of a command is allowed to the agent: with Shell anything,
// otherwise what its tools allow (git -> git status...) and the grants.
func BashAllowed(cmd string, tools, granted []string) bool {
	if slices.Contains(tools, "shell") {
		return true
	}
	var rules []string
	for _, name := range tools {
		rules = append(rules, toolRules[name]...)
	}
	for _, g := range granted {
		rules = append(rules, "Bash("+g+":*)")
	}
	return bashMatches(cmd, rules)
}

// Request: a request for "Needs you" from a denied command (Kind = store.Access*).
type Request struct {
	Prefix string
	Kind   string
}

// NoShellRequests splits the command denied to an agent without Shell into requests, piece by piece:
// a Block rule = no request (blocked); an Ask rule = the rule's prefix (if it has no grant already);
// a fixed denial (npm install without packages) = tool request; an allowed piece = nothing;
// otherwise the computed prefix. With no request and no Block the tool request (Enable Shell) stays,
// so the user sees the denial.
func NoShellRequests(cmd string, tools []string, rules []store.CommandRule, granted []string) (reqs []Request, blocked bool) {
	add := func(r Request) {
		if !slices.Contains(reqs, r) {
			reqs = append(reqs, r)
		}
	}
	for _, part := range splitCommand(cmd) {
		mode, pfx := MatchCommand(part, rules)
		if mode != store.CmdBlock && mode != store.CmdAsk {
			mode, pfx = DenyingRule(part, rules)
		}
		switch {
		case mode == store.CmdBlock:
			blocked = true
		case mode == store.CmdAsk:
			if !slices.Contains(granted, pfx) {
				add(Request{pfx, store.AccessAsk})
			}
		case bashMatches(part, denyFor(tools)):
			add(Request{"", store.AccessTool})
		case BashAllowed(part, tools, granted), readOnlyCommands[firstWord(part)]:
			// already allowed (by tools, grants or by claude itself)
		default:
			if pfx, err := NormalizePrefix(CommandPrefix(part)); err == nil {
				add(Request{pfx, store.AccessCommand})
			} else {
				// too broad or with shell characters: it cannot be approved as a prefix, only Enable Shell
				add(Request{"", store.AccessTool})
			}
		}
	}
	if len(reqs) == 0 && !blocked {
		reqs = []Request{{"", store.AccessTool}}
	}
	return reqs, blocked
}

// firstWord: the first word of a piece of a command.
func firstWord(cmd string) string {
	if f := strings.Fields(cmd); len(f) > 0 {
		return f[0]
	}
	return ""
}
