package library

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"
)

// ProbeMCP starts a local MCP server, asks it for tools/list and returns the tool names.
// The process is stopped at timeout and on return.
func ProbeMCP(command string, args []string, env map[string]string, timeout time.Duration) ([]string, error) {
	return ProbeMCPIn("", command, args, env, timeout)
}

// probeEnvKeys: the only variables inherited by the probe server; the rest of HobStack's environment (tokens etc.) does not reach it.
var probeEnvKeys = []string{"PATH", "HOME", "LANG", "TMPDIR", "SystemRoot", "TEMP"}

// ProbeMCPIn is like ProbeMCP, but starts the process in dir ("" = the current folder) and with a cleaned environment.
func ProbeMCPIn(dir, command string, args []string, env map[string]string, timeout time.Duration) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, command, args...) // at ctx.Done() it kills the process
	cmd.Dir = dir
	cmd.Env = nil
	for _, k := range probeEnvKeys {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	setProcessGroup(cmd) // on timeout the whole group is killed, not only the process
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	// on timeout we close the pipes, so Scan does not stay blocked on a child that keeps stdout open
	stop := context.AfterFunc(ctx, func() { stdin.Close(); stdout.Close() })
	defer func() {
		stop()
		stdin.Close()
		_ = killTree(cmd)
		cancel()
		_ = cmd.Wait()
	}()

	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"hobstack","version":"1"}}}`
	for _, line := range []string{init,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`} {
		if _, err := io.WriteString(stdin, line+"\n"); err != nil {
			return nil, fmt.Errorf("server closed its input: %w", err)
		}
	}

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20) // a line is at most 1 MB
	for sc.Scan() {
		var m struct {
			ID    json.Number `json:"id"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
			Result struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
			} `json:"result"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil || m.ID.String() != "2" {
			continue // log or another response
		}
		if m.Error != nil {
			return nil, errors.New("tools/list failed: " + m.Error.Message)
		}
		names := []string{}
		for _, t := range m.Result.Tools {
			names = append(names, t.Name)
		}
		return names, nil
	}
	if ctx.Err() != nil {
		return nil, errors.New("the server did not answer in time")
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("reading the server output: %w", err)
	}
	return nil, errors.New("the server exited without listing its tools")
}
