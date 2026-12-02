package prompt

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"hobstack/internal/store"
)

// ValidTools are the tools you can tick on an agent, in the UI order.
var ValidTools = []string{"write", "shell", "packages", "git", "web"}

// toolRules translates each tool into permissions.allow rules of Claude Code.
var toolRules = map[string][]string{
	"write": {"Edit", "Write", "NotebookEdit"},
	"shell": {"Bash"},
	"git": {"Bash(git status:*)", "Bash(git diff:*)", "Bash(git log:*)", "Bash(git add:*)",
		"Bash(git commit:*)", "Bash(git checkout -b:*)"},
	"web": {"WebSearch", "WebFetch"},
	// git-read: git for reading only, in runs without a task (internal name, not shown in the UI)
	"git-read": {"Bash(git status:*)", "Bash(git diff:*)", "Bash(git log:*)", "Bash(git show:*)", "Bash(git blame:*)"},
	"packages": packageRules,
}

// packageRules are the package installs: denied by default, allowed only
// to agents with the "packages" tool (works without "shell" too).
var packageRules = []string{
	"Bash(npm install:*)", "Bash(npm i:*)", "Bash(npm add:*)", "Bash(npm ci:*)",
	"Bash(yarn add:*)", "Bash(pnpm add:*)", "Bash(pnpm install:*)", "Bash(pnpm i:*)", "Bash(bun add:*)",
	"Bash(composer require:*)", "Bash(composer install:*)", "Bash(go get:*)", "Bash(go install:*)",
	"Bash(pip install:*)", "Bash(pip3 install:*)", "Bash(cargo add:*)", "Bash(cargo install:*)", "Bash(gem install:*)",
}

// alwaysAllow: reading and the team tools are allowed to any agent.
var alwaysAllow = []string{"Read", "Glob", "Grep", "mcp__team__*"}

// denyAlways blocks the internal Claude Code tools that overlap with the team.
// Without them, the lead uses the internal TaskCreate list instead of mcp__team__create_task
// (verified 2026-09-29). The risky Bash commands (git push, sudo...) are no longer here:
// they come from the command rules (store.CommandRule), through cmdDeny / AlwaysDeniedBash.
// Package installs (packageRules) are added to deny only without the "packages" tool.
var denyAlways = []string{
	"TaskCreate", "TaskUpdate", "TaskList", "TaskGet", "TodoWrite", "Agent",
}

// denyFor: the fixed denials for an agent with the given tools.
func denyFor(tools []string) []string {
	if slices.Contains(tools, "packages") {
		return denyAlways
	}
	return slices.Concat(denyAlways, packageRules)
}

// AlwaysDeniedTool says whether the tool (without arguments, e.g. TaskUpdate) is in the
// fixed denial list: a denial of it is intentional, not an access request.
func AlwaysDeniedTool(tool string) bool {
	return !strings.HasPrefix(tool, "Bash(") && slices.Contains(denyAlways, tool)
}

// AlwaysDeniedBash says whether a Bash command is denied even with Shell on:
// by the Ask / Block rules (git push, sudo...) or by package installs, which count
// only for an agent without the "packages" tool.
func AlwaysDeniedBash(command string, tools []string, rules []store.CommandRule) bool {
	if bashMatches(command, denyFor(tools)) {
		return true
	}
	// claude refuses on any matching deny, even if a longer Allow also matches
	mode, _ := DenyingRule(command, rules)
	return mode != ""
}

// NeedsPackages says whether a Bash command installs packages (npm install...):
// a denial of it is solved with the "packages" tool.
func NeedsPackages(command string) bool {
	return bashMatches(command, packageRules)
}

var danglingRedirect = regexp.MustCompile(`^[0-9]*>+$`)

// PackageCommand returns the first piece of a chained command that installs packages ("" if none):
// the part of a long command that the user has to allow.
func PackageCommand(command string) string {
	for _, cmd := range splitCommand(command) {
		if bashMatches(cmd, packageRules) {
			// splitCommand cuts "2>&1" at "&": drop the dangling redirect left at the end ("... 2>")
			words := strings.Fields(cmd)
			for len(words) > 1 && danglingRedirect.MatchString(words[len(words)-1]) {
				words = words[:len(words)-1]
			}
			return strings.Join(words, " ")
		}
	}
	return ""
}

// bashMatches says whether any piece of the command matches a Bash(prefix:*)
// rule. Commands chained with &&, ||, ; or | are checked piece by piece, as in Claude Code.
func bashMatches(command string, rules []string) bool {
	for _, cmd := range splitCommand(command) {
		for _, rule := range rules {
			prefix, ok := strings.CutPrefix(rule, "Bash(")
			if !ok {
				continue
			}
			prefix = strings.TrimSuffix(prefix, ":*)")
			if cmd == prefix || strings.HasPrefix(cmd, prefix+" ") {
				return true
			}
		}
	}
	return false
}

// Settings returns the JSON for --settings. In -p mode, what is missing from
// allow or appears in deny is refused automatically, without asking anyone.
// writeDirs: the folders the agent writes to with the write tool (its own and the folder with
// the project files); with none, it writes anywhere.
// extraAllow: the MCP servers from Library; only "mcp__<server>" is accepted (the whole server),
// nothing with a wildcard, parentheses or a specific tool, so Library cannot widen the permissions.
// cmdDeny: the denied command prefixes (from DenyPrefixes), put in deny as Bash(prefix:*).
// granted: the prefixes approved from "Needs you" for this run, put in allow as Bash(prefix:*)
// (also for agents without Shell). A deny (Block, fixed denial) still wins.
func Settings(tools []string, writeDirs []string, extraAllow, cmdDeny, granted []string) string {
	allow := slices.Clone(alwaysAllow)
	for _, rule := range extraAllow {
		if libraryServerRule.MatchString(rule) && rule != "mcp__team" {
			allow = append(allow, rule)
		}
	}
	for _, name := range append(slices.Clone(ValidTools), "git-read") {
		if !slices.Contains(tools, name) {
			continue
		}
		if name == "write" && len(writeDirs) > 0 {
			for _, dir := range writeDirs {
				for _, tool := range toolRules["write"] {
					allow = append(allow, tool+"("+pathRule(dir)+")")
				}
			}
			continue
		}
		allow = append(allow, toolRules[name]...)
	}
	for _, g := range granted {
		// the prefixes come from rules or from CommandPrefix; nothing that could break out of Bash(...:*)
		if g != "" && !strings.ContainsAny(g, "()*") {
			allow = append(allow, "Bash("+g+":*)")
		}
	}
	deny := slices.Clone(denyFor(tools))
	for _, p := range cmdDeny {
		deny = append(deny, "Bash("+p+":*)")
	}
	b, _ := json.Marshal(map[string]any{
		"permissions": map[string]any{"allow": allow, "deny": deny},
	})
	return string(b)
}

// libraryServerRule: the server name has the safe Library form (without "__", so without a specific tool).
var libraryServerRule = regexp.MustCompile(`^mcp__[a-z][a-z0-9-]{1,39}$`)

// pathRule: everything under dir, in the Claude Code rule syntax. An absolute path
// starts with "//" (e.g. //Users/ana/shop/**); on Windows C:\x becomes //c/x/**.
func pathRule(dir string) string {
	p := filepath.Clean(dir)
	if v := filepath.VolumeName(p); len(v) == 2 && v[1] == ':' {
		p = "/" + strings.ToLower(v[:1]) + p[2:]
	}
	return "/" + strings.TrimSuffix(filepath.ToSlash(p), "/") + "/**"
}

// MCPConfig returns the JSON for --mcp-config: the "team" server (our own app)
// plus the Library servers installed in the project (extra may be nil).
// A Library server cannot take the name "team".
func MCPConfig(url string, extra map[string]any) string {
	servers := map[string]any{"team": map[string]any{"type": "http", "url": url}}
	for name, cfg := range extra {
		if name != "team" {
			servers[name] = cfg
		}
	}
	b, _ := json.Marshal(map[string]any{"mcpServers": servers})
	return string(b)
}

// ReadOnlyTools: the tools of a run without a task (chat, notifications): without write and packages,
// git for reading only; web and shell stay (the shell goes through the command rules, so the agent
// can check something: logs, docker exec, queries). Changes are made only on a task.
func ReadOnlyTools(tools []string) []string {
	out := []string{}
	for _, name := range tools {
		switch name {
		case "git":
			out = append(out, "git-read")
		case "web", "shell":
			out = append(out, name)
		}
	}
	return out
}
