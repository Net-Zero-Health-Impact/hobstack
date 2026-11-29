package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Check sends a short message with the given account (env) and says whether authentication works.
// It runs in an empty temporary folder, without tools (a single turn), directly, not through
// Start: no log and no SSE. Without the user's settings, MCP servers and skills:
// with them, the installed plugins inflated the context to ~130k tokens ($0.13 per check,
// measured with claude 2.1.295); this way it costs under a tenth of a cent.
func (m *Manager) Check(ctx context.Context, env []string) error {
	bin := m.Claude()
	if bin == "" {
		return ErrNoClaude
	}
	dir, err := os.MkdirTemp("", "hobstack-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	cmd := exec.CommandContext(ctx, bin, "-p", "Reply with OK", "--model", "haiku",
		"--output-format", "json", "--setting-sources", "", "--strict-mcp-config",
		"--disable-slash-commands", "--tools", "")
	cmd.Dir = dir
	cmd.Env = procEnv(env)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, runErr := cmd.Output()
	if res, ok := lastResult(out); ok {
		if !res.IsError {
			return nil
		}
		for _, msg := range []string{strings.TrimSpace(res.Result), strings.Join(res.Errors, "; "), res.Subtype} {
			if msg != "" {
				return errors.New(msg)
			}
		}
		return errors.New("the check failed")
	}
	if ctx.Err() != nil {
		return errors.New("claude did not answer in time")
	}
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		return errors.New(msg)
	}
	if runErr != nil {
		return fmt.Errorf("cannot run claude: %w", runErr)
	}
	return errors.New("claude exited without a result")
}

type checkResult struct {
	Type    string   `json:"type"`
	Subtype string   `json:"subtype"`
	IsError bool     `json:"is_error"`
	Result  string   `json:"result"`
	Errors  []string `json:"errors"`
}

// lastResult looks for the last "result" event in the output (json or stream-json).
func lastResult(out []byte) (checkResult, bool) {
	var found checkResult
	ok := false
	for _, line := range bytes.Split(out, []byte("\n")) {
		var r checkResult
		if json.Unmarshal(bytes.TrimSpace(line), &r) == nil && r.Type == "result" {
			found, ok = r, true
		}
	}
	return found, ok
}

// AuthStatus: the default account, from `claude auth status --json` (inherited environment, as for Default).
type AuthStatus struct {
	LoggedIn         bool   `json:"loggedIn"`
	AuthMethod       string `json:"authMethod"`
	Email            string `json:"email"`
	SubscriptionType string `json:"subscriptionType"`
}

func (m *Manager) AuthStatus(ctx context.Context) (AuthStatus, error) {
	bin := m.Claude()
	if bin == "" {
		return AuthStatus{}, ErrNoClaude
	}
	out, err := exec.CommandContext(ctx, bin, "auth", "status", "--json").Output()
	var st AuthStatus
	// 	// logged out: claude may exit with a non-zero code, but it still writes the JSON
	if jerr := json.Unmarshal(out, &st); jerr != nil {
		if err != nil {
			return AuthStatus{}, err
		}
		return AuthStatus{}, jerr
	}
	return st, nil
}
