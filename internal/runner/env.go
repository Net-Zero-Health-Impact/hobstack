package runner

import (
	"os"
	"slices"
	"strings"
)

// authVars pick the account (or provider) claude runs with. A run with its own account
// (Spec.Env) does not inherit them from the shell that started hobstack: an inherited API key or
// gateway would win over the account's token, and the work would end up on another account.
var authVars = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL",
	"CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX"}

// cleanEnv removes authVars from the environment (on Windows the names are case-insensitive).
func cleanEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if slices.ContainsFunc(authVars, func(v string) bool { return strings.EqualFold(v, k) }) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// procEnv: the claude process's environment. Without its own env (Default) it inherits everything (nil);
// with its own env it removes the inherited account variables and adds the given ones.
func procEnv(extra []string) []string {
	if len(extra) == 0 {
		return nil
	}
	return append(cleanEnv(os.Environ()), extra...)
}

// authMarkers: fragments of claude's authentication errors (expired or
// revoked token, logged out, invalid key). Compared case-insensitively.
var authMarkers = []string{"authentication_error", "failed to authenticate", "invalid api key", "oauth token",
	"not logged in", "/login", "api error: 401"}

// IsAuthError says whether a run's error comes from authentication.
func IsAuthError(msg string) bool {
	m := strings.ToLower(msg)
	for _, s := range authMarkers {
		if strings.Contains(m, s) {
			return true
		}
	}
	return false
}
