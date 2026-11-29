package mcpregistry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
)

// The sources shown in the UI.
const (
	SourceClaudeCode    = "Claude Code"
	SourceClaudeDesktop = "Claude Desktop"
)

// LocalServer is an MCP server found in the user's Claude configs.
// Env has ONLY the variable names; the values (and the remote headers) are not read any further.
type LocalServer struct {
	Source        string   `json:"source"`
	Name          string   `json:"name"`
	Kind          string   `json:"kind"` // "local" | "remote"
	Command       string   `json:"command"`
	Args          []string `json:"args"`
	URL           string   `json:"url"`
	Env           []EnvVar `json:"env"`
	SuggestedName string   `json:"suggestedName"`
	Installable   bool     `json:"installable"`
	Reason        string   `json:"reason,omitempty"` // why it cannot be installed
}

// configServer is an entry in mcpServers. From env and headers we decode only the keys (the values stay
// RawMessage and do not leave the function).
type configServer struct {
	Type    string                     `json:"type"`
	Command string                     `json:"command"`
	Args    []string                   `json:"args"`
	URL     string                     `json:"url"`
	Env     map[string]json.RawMessage `json:"env"`
	Headers map[string]json.RawMessage `json:"headers"`
}

// claudeConfig is decoded in pieces: a broken entry skips only itself, not the whole file.
type claudeConfig struct {
	MCPServers json.RawMessage            `json:"mcpServers"`
	Projects   map[string]json.RawMessage `json:"projects"`
}

// decodeServers decodes an mcpServers object entry by entry; invalid entries are skipped.
func decodeServers(raw json.RawMessage) map[string]configServer {
	var entries map[string]json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	out := map[string]configServer{}
	for name, e := range entries {
		var c configServer
		if json.Unmarshal(e, &c) == nil {
			out[name] = c
		}
	}
	return out
}

// projectServers extracts mcpServers from an entry in projects (or nothing, if it is not an object).
func projectServers(raw json.RawMessage) map[string]configServer {
	var p struct {
		MCPServers json.RawMessage `json:"mcpServers"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return nil
	}
	return decodeServers(p.MCPServers)
}

// LocalServers reads ~/.claude.json (the top-level mcpServers + projects.*.mcpServers) and the
// Claude Desktop config. Missing files or ones with invalid JSON are ignored. Order: Claude Code (top, then
// the projects sorted by path), then Claude Desktop; in each group sorted by name.
func LocalServers(home string) []LocalServer {
	out := []LocalServer{}
	seen := map[string]bool{}
	add := func(source string, servers map[string]configServer) {
		names := make([]string, 0, len(servers))
		for n := range servers {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			s, ok := toLocal(source, n, servers[n])
			if !ok {
				continue
			}
			// the same server (source + name + command/URL) from several projects appears once
			key := source + "\x00" + n + "\x00" + s.Command + "\x00" + strings.Join(s.Args, "\x00") + "\x00" + s.URL
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, s)
		}
	}

	var code claudeConfig
	if readJSON(filepath.Join(home, ".claude.json"), &code) {
		add(SourceClaudeCode, decodeServers(code.MCPServers))
		paths := make([]string, 0, len(code.Projects))
		for p := range code.Projects {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			add(SourceClaudeCode, projectServers(code.Projects[p]))
		}
	}

	var desktop claudeConfig
	if readJSON(desktopConfigPath(home, runtime.GOOS), &desktop) {
		add(SourceClaudeDesktop, decodeServers(desktop.MCPServers))
	}
	return out
}

func toLocal(source, name string, c configServer) (LocalServer, bool) {
	s := LocalServer{Source: source, Name: name, SuggestedName: SuggestName(name)}
	switch {
	case c.Type == "http" || c.Type == "sse" || c.Type == "streamable-http" || (c.Command == "" && c.URL != ""):
		if c.URL == "" {
			return LocalServer{}, false
		}
		s.Kind = "remote"
		s.URL = c.URL
	case c.Command != "":
		s.Kind = "local"
		s.Command = c.Command
		s.Args = slices.Clone(c.Args)
	default:
		return LocalServer{}, false
	}
	keys := make([]string, 0, len(c.Env))
	for k := range c.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		s.Env = append(s.Env, EnvVar{Name: k, Stored: true})
	}

	// credentials in arguments / URL are hidden here, so the value does not leave the process
	// Accepted limit: a secret found only in a URL path or an empty value with no name to
	// recognize it by (e.g. a Slack webhook path) cannot be found; the user confirms the command at Install.
	var hidden, h bool
	s.Args, hidden = redactList(s.Args)
	if r, hc := redactList([]string{s.Command}); hc {
		s.Command, hidden = r[0], true
	}
	if s.URL != "" {
		if s.URL, h = redactURL(s.URL); h {
			hidden = true
		}
	}

	s.Installable = true
	switch {
	case hidden:
		s.Installable, s.Reason = false, ReasonCredential
	case s.Kind == "remote" && (len(c.Headers) > 0 || len(c.Env) > 0):
		// the headers / variables of a remote server would be lost at install
		s.Installable, s.Reason = false, ReasonNeedsHeaders
	case !validEnvNames(s.Env):
		s.Installable, s.Reason = false, ReasonEnvNames
	}
	return s, true
}

// readJSON returns false if the file is missing or is not valid JSON.
func readJSON(path string, v any) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return json.Unmarshal(b, v) == nil
}

// desktopConfigPath is the Claude Desktop config path on each system.
func desktopConfigPath(home, goos string) string {
	const file = "claude_desktop_config.json"
	switch goos {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "Claude", file)
	case "windows":
		if appData := os.Getenv("APPDATA"); appData != "" {
			return filepath.Join(appData, "Claude", file)
		}
		return filepath.Join(home, "AppData", "Roaming", "Claude", file)
	default:
		return filepath.Join(home, ".config", "Claude", file)
	}
}
