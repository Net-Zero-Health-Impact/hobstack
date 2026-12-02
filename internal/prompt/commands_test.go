package prompt

import (
	"slices"
	"strings"
	"testing"

	"hobstack/internal/store"
)

func rules(pairs ...string) []store.CommandRule {
	var out []store.CommandRule
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, store.CommandRule{Prefix: pairs[i], Mode: pairs[i+1]})
	}
	return out
}

func TestNormalizePrefix(t *testing.T) {
	if p, err := NormalizePrefix("  git   push "); err != nil || p != "git push" {
		t.Fatalf("%q %v", p, err)
	}
	for _, bad := range []string{"", "   ", "git push; rm", "a && b", "echo $HOME", "x|y", "`id`", "a\nb", "rm *", `a\b`, "x{y}", "a?", `say "hi"`, strings.Repeat("a", 81)} {
		if _, err := NormalizePrefix(bad); err == nil {
			t.Fatalf("accepted: %q", bad)
		}
	}
}

func TestValidateRules(t *testing.T) {
	if _, err := ValidateRules(rules("git push", "ask", "git  push", "allow")); err == nil {
		t.Fatal("a duplicate after normalization was accepted")
	}
	if _, err := ValidateRules(rules("git push", "maybe")); err == nil {
		t.Fatal("an unknown state was accepted")
	}
	got, err := ValidateRules(rules(" docker ", "block"))
	if err != nil || got[0].Prefix != "docker" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestEffectiveAndMatch(t *testing.T) {
	global := rules("git push", "ask", "rm -rf", "ask", "sudo", "block", "git", "allow")
	project := rules("git push", "allow", "docker", "block")
	eff := EffectiveRules(global, project)
	cases := []struct{ cmd, mode, prefix string }{
		{"git push origin main", "allow", "git push"}, // the project replaced the global rule
		{"git status", "allow", "git"},
		{"git pushx", "allow", "git"},             // whole words: "git push" does not catch "git pushx"
		{"echo ok && sudo rm x", "block", "sudo"}, // chained command: the second piece
		{"ls ; rm -rf build", "ask", "rm -rf"},
		{"docker ps | grep x", "block", "docker"},
		{"ls -la", "", ""},
	}
	for _, c := range cases {
		mode, prefix := MatchCommand(c.cmd, eff)
		if mode != c.mode || prefix != c.prefix {
			t.Errorf("%q -> %s %s, want %s %s", c.cmd, mode, prefix, c.mode, c.prefix)
		}
	}
	// Block wins over Ask across pieces
	if mode, _ := MatchCommand("rm -rf x && sudo y", eff); mode != "block" {
		t.Fatalf("mode = %s", mode)
	}
}

func TestDenyBlockedWarnings(t *testing.T) {
	eff := rules("git push", "ask", "sudo", "block", "git", "block", "git status", "allow")
	deny := DenyPrefixes(eff, []string{"git push"})
	if strings.Join(deny, ",") != "git,sudo" {
		t.Fatalf("deny = %v", deny)
	}
	if strings.Join(BlockedPrefixes(eff), ",") != "git,sudo" {
		t.Fatalf("blocked = %v", BlockedPrefixes(eff))
	}
	w := RuleWarnings(eff)
	if len(w) != 1 || !strings.Contains(w[0], "git status") || !strings.Contains(w[0], `"git"`) {
		t.Fatalf("warnings = %v", w)
	}
}

func TestMatchCommandSplitting(t *testing.T) {
	eff := rules("sudo", "block", "git push", "ask", "rm -rf", "ask")
	cases := []struct{ cmd, mode, prefix string }{
		{"ls\nsudo rm x", "block", "sudo"},
		{"echo $(sudo x)", "block", "sudo"},
		{"(sudo x)", "block", "sudo"},
		{"FOO=1 BAR=2 git push origin", "ask", "git push"},
		{"echo `rm -rf /`", "ask", "rm -rf"},
		{"sudo\tls", "block", "sudo"},
	}
	for _, c := range cases {
		mode, prefix := MatchCommand(c.cmd, eff)
		if mode != c.mode || prefix != c.prefix {
			t.Errorf("%q -> %s %s, want %s %s", c.cmd, mode, prefix, c.mode, c.prefix)
		}
		if !AlwaysDeniedBash(c.cmd, nil, eff) || !bashMatches(c.cmd, []string{"Bash(" + c.prefix + ":*)"}) {
			t.Errorf("%q: AlwaysDeniedBash / bashMatches", c.cmd)
		}
	}
}

func TestDenyingRule(t *testing.T) {
	r := rules("git", store.CmdAsk, "git status", store.CmdAllow, "docker", store.CmdBlock, "git push", store.CmdAsk)
	if m, p := DenyingRule("git status", r); m != store.CmdAsk || p != "git" {
		t.Fatalf("%s %s", m, p)
	}
	if m, p := DenyingRule("git push && docker ps", r); m != store.CmdBlock || p != "docker" {
		t.Fatalf("%s %s", m, p)
	}
	if m, p := DenyingRule("git push origin", r); m != store.CmdAsk || p != "git push" {
		t.Fatalf("%s %s", m, p)
	}
	if m, _ := DenyingRule("ls", r); m != "" {
		t.Fatal(m)
	}
}

func TestGrantDoesNotLiftBlock(t *testing.T) {
	rules := []store.CommandRule{{Prefix: "git push", Mode: store.CmdAsk}, {Prefix: "sudo", Mode: store.CmdBlock}}
	got := DenyPrefixes(rules, []string{"git push", "sudo"})
	if len(got) != 1 || got[0] != "sudo" {
		t.Fatalf("%v", got)
	}
}

func TestAlwaysDeniedBashAnyDeny(t *testing.T) {
	rules := []store.CommandRule{{Prefix: "git", Mode: store.CmdAsk}, {Prefix: "git status", Mode: store.CmdAllow}}
	if !AlwaysDeniedBash("git status", []string{"shell"}, rules) {
		t.Fatal("git status is refused by git (Ask), even if git status is Allow")
	}
}

func TestCommandPrefix(t *testing.T) {
	for in, want := range map[string]string{
		`git stash push -u -m "x" -- app/`: "git stash",
		"ls -la":                           "ls",
		"php artisan migrate --force":      "php artisan migrate",
		"php -v":                           "",
		"make":                             "make",
		"git -C dir status":                "",
		"bash -c ls":                       "",
		"env X=1 make":                     "",
		"python3 -c 'print(1)'":            "",
		"sudo ls":                          "",
		"npx prettier --write .":           "npx prettier",
		"./vendor/bin/phpunit --filter X":  "./vendor/bin/phpunit",
		"":                                 "",
	} {
		if got := CommandPrefix(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestNoShellRequests(t *testing.T) {
	rules := []store.CommandRule{{Prefix: "git push", Mode: store.CmdAsk}, {Prefix: "sudo", Mode: store.CmdBlock}}
	git := []string{"git"}
	cases := []struct {
		cmd     string
		tools   []string
		granted []string
		want    []Request
		blocked bool
	}{
		// git stash is not in the git tool: computed prefix
		{"git stash push -u", git, nil, []Request{{"git stash", store.AccessCommand}}, false},
		// the allowed piece (git status) makes no request
		{"git status && git stash", git, nil, []Request{{"git stash", store.AccessCommand}}, false},
		// with grant: nothing to ask, the tool request (Enable Shell) stays
		{"git stash", git, []string{"git stash"}, []Request{{"", store.AccessTool}}, false},
		// Ask rule: the rule's prefix
		{"git push origin main", git, nil, []Request{{"git push", store.AccessAsk}}, false},
		// Block: no request
		{"sudo ls", git, nil, nil, true},
		// fixed denial (install without packages): tool request
		{"npm install x", git, nil, []Request{{"", store.AccessTool}}, false},
		// prefix too broad (flag instead of subcommand, interpreter): only Enable Shell
		{"git -C app stash", git, nil, []Request{{"", store.AccessTool}}, false},
		{"bash -c 'git stash'", git, nil, []Request{{"", store.AccessTool}}, false},
		// cd and the read filters are allowed by claude itself: no card for them;
		// "cd dir && git ..." it denies anyway without Shell (verified with claude 2.1.295): Enable Shell stays
		{"cd sub && git log --oneline -1", git, nil, []Request{{"", store.AccessTool}}, false},
		{"git stash list | head -1", git, nil, []Request{{"git stash", store.AccessCommand}}, false},
		// install variants: fixed denial (Allow package installs), not a prefix
		{"npm i lodash", git, nil, []Request{{"", store.AccessTool}}, false},
		{"yarn add x && pnpm add y", git, nil, []Request{{"", store.AccessTool}}, false},
		// prefix with shell characters: it cannot be approved as a prefix
		{"~/bin/deploy --prod", git, nil, []Request{{"", store.AccessTool}}, false},
		// two unknown pieces, without duplicates
		{"cd app && make build && make test", nil, nil, []Request{{"make build", store.AccessCommand}, {"make test", store.AccessCommand}}, false},
	}
	for _, c := range cases {
		got, blocked := NoShellRequests(c.cmd, c.tools, rules, c.granted)
		if !slices.Equal(got, c.want) || blocked != c.blocked {
			t.Errorf("%q: %+v %v, want %+v %v", c.cmd, got, blocked, c.want, c.blocked)
		}
	}
}

func TestNeedsPackagesVariants(t *testing.T) {
	for _, c := range []string{"npm i x", "npm add x", "npm ci", "yarn add x", "pnpm add x", "pnpm i", "pnpm install",
		"bun add x", "pip3 install x", "composer install", "go install x@latest", "cargo add x", "cargo install x", "gem install x"} {
		if !NeedsPackages(c) || !AlwaysDeniedBash(c, []string{"git"}, nil) || AlwaysDeniedBash(c, []string{"packages"}, nil) {
			t.Errorf("%q", c)
		}
	}
	for _, c := range []string{"npm init", "npm test", "npm run build", "go test ./...", "composer dump-autoload"} {
		if NeedsPackages(c) {
			t.Errorf("%q is not an install", c)
		}
	}
}

func TestPackageCommand(t *testing.T) {
	cases := map[string]string{
		`cd app && mkdir -p out && npm i remotion react 2>&1 | tail -3`: "npm i remotion react",
		"ls -la":                     "",
		"(uv venv && pip install x)": "pip install x",
	}
	for in, want := range cases {
		if got := PackageCommand(in); got != want {
			t.Errorf("PackageCommand(%q) = %q, want %q", in, got, want)
		}
	}
}
