package library

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"hobstack/internal/mcp"
	"hobstack/internal/store"
)

var (
	secretNameRe = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,63}$`)
	needsAllowed = []string{"network", "write", "browser", "shell"}
)

// reservedEnv: variables that change how a process starts; a secret with such a name could hijack the tool.
var reservedEnv = []string{"PATH", "HOME", "SHELL", "LD_PRELOAD", "LD_LIBRARY_PATH", "BASH_ENV", "ENV", "IFS", "PS4"}

// ValidSecretName: a secret's name looks like META_TOKEN (becomes an environment variable), without reserved names.
func ValidSecretName(s string) bool {
	return secretNameRe.MatchString(s) && !slices.Contains(reservedEnv, s) && !strings.HasPrefix(s, "DYLD_")
}

// ValidateInput checks everything that needs no disk, for the agents' proposals and for the user-made items.
// Returns the cleaned fields. byUser: a local MCP server may lack files (e.g. `npx -y package`).
func ValidateInput(in mcp.LibraryInput, byUser bool) (mcp.LibraryInput, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	in.Entry = strings.TrimSpace(in.Entry)
	in.Command = strings.TrimSpace(in.Command)
	in.URL = strings.TrimSpace(in.URL)
	if in.Kind != store.KindTool && in.Kind != store.KindSkill && in.Kind != store.KindMCP {
		return in, errors.New("kind: tool, skill or mcp")
	}
	if !safeName.MatchString(in.Name) {
		return in, errors.New("name: lowercase letters, digits and dashes, 2-40 characters, starting with a letter (e.g. pdf-offer)")
	}
	// "team" is the application's MCP server; a Library server with the same name would override it
	if in.Kind == store.KindMCP && in.Name == "team" {
		return in, errors.New(`name: "team" is reserved for the app's own MCP server`)
	}
	if n := len([]rune(in.Description)); n < 1 || n > 300 {
		return in, errors.New("description: 1-300 characters")
	}
	for _, n := range in.Needs {
		if !slices.Contains(needsAllowed, n) {
			return in, fmt.Errorf("needs: %q is not one of %s", n, strings.Join(needsAllowed, ", "))
		}
	}
	for _, s := range in.Secrets {
		if !secretNameRe.MatchString(s) {
			return in, fmt.Errorf("secrets: %q must look like META_TOKEN (capital letters, digits, underscores)", s)
		}
		if !ValidSecretName(s) {
			return in, fmt.Errorf("secrets: %q is reserved (it changes how processes start); pick another name", s)
		}
	}
	remote := in.Kind == store.KindMCP && in.URL != ""
	switch in.Kind {
	case store.KindSkill:
		if !slices.Contains(in.Files, "SKILL.md") {
			return in, errors.New("a skill needs SKILL.md in files")
		}
	case store.KindTool:
		if in.Entry == "" || !slices.Contains(in.Files, in.Entry) {
			return in, errors.New("a tool needs entry: one of the files, the one to run")
		}
		// the wrapper with secrets is written in bin/<name>/run and would overwrite the file
		if len(in.Secrets) > 0 && filepath.Clean(in.Entry) == "run" {
			return in, errors.New(`entry: "run" is reserved for tools with secrets; rename the file`)
		}
	case store.KindMCP:
		if remote {
			u, err := url.Parse(in.URL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return in, errors.New("url: a full http(s) address")
			}
			if in.Command != "" {
				return in, errors.New("an mcp is either remote (url) or local (command), not both")
			}
			// the remote server receives only AUTH_TOKEN, as Authorization: Bearer
			if len(in.Secrets) > 1 || (len(in.Secrets) == 1 && in.Secrets[0] != "AUTH_TOKEN") {
				return in, errors.New(`secrets: a remote mcp can only have AUTH_TOKEN (sent as "Authorization: Bearer"), or none`)
			}
		} else if in.Command == "" {
			return in, errors.New("an mcp needs command (local) or url (remote)")
		}
	}
	// remote mcp: the files are optional (nothing to start locally); otherwise at least one
	if !remote && len(in.Files) == 0 && !(byUser && in.Kind == store.KindMCP) {
		return in, errors.New("files: at least one file")
	}
	return in, nil
}
