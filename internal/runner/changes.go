package runner

import (
	"encoding/json"
	"strings"
)

const (
	maxPatchChars = 200000 // sum of the line lengths in a patch
	maxCommandLen = 2000
)

// Hunk is a block from claude's structuredPatch.
// Lines have prefix "-", "+" or " " (context).
type Hunk struct {
	OldStart int      `json:"oldStart"`
	OldLines int      `json:"oldLines"`
	NewStart int      `json:"newStart"`
	NewLines int      `json:"newLines"`
	Lines    []string `json:"lines"`
}

// FileChange is a file change made by a tool (Write, Edit, ...).
type FileChange struct {
	Tool      string // "Write", "Edit", "MultiEdit", "NotebookEdit"
	Path      string // absolute, as in the input
	Kind      string // "create", "update" (Write over an existing one), "edit"
	Patch     []Hunk
	Truncated bool
}

// pendingCall is a tool_use seen, waiting for the result.
type pendingCall struct {
	name  string
	input map[string]any
}

func (t *tracker) observeAssistant(line []byte) {
	var ev struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &ev) != nil {
		return
	}
	var blocks []struct {
		Type  string         `json:"type"`
		ID    string         `json:"id"`
		Name  string         `json:"name"`
		Input map[string]any `json:"input"`
	}
	if json.Unmarshal(ev.Message.Content, &blocks) != nil {
		return // content can also be a string
	}
	for _, b := range blocks {
		if b.Type != "tool_use" || b.ID == "" {
			continue
		}
		t.toolUses = append(t.toolUses, b.Name)
		switch b.Name {
		case "Write", "Edit", "MultiEdit", "NotebookEdit", "Bash":
			if t.pending == nil {
				t.pending = map[string]pendingCall{}
			}
			t.pending[b.ID] = pendingCall{name: b.Name, input: b.Input}
		}
	}
}

func (t *tracker) observeUser(line []byte) {
	var ev struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
		ToolUseResult json.RawMessage `json:"tool_use_result"`
	}
	if json.Unmarshal(line, &ev) != nil {
		return
	}
	var blocks []struct {
		Type      string `json:"type"`
		ToolUseID string `json:"tool_use_id"`
		IsError   *bool  `json:"is_error"` // can be null
	}
	if json.Unmarshal(ev.Message.Content, &blocks) != nil {
		return // content can be a string
	}
	var results int
	for _, b := range blocks {
		if b.Type == "tool_result" {
			results++
		}
	}
	for _, b := range blocks {
		if b.Type != "tool_result" {
			continue
		}
		call, ok := t.pending[b.ToolUseID]
		if !ok {
			continue
		}
		delete(t.pending, b.ToolUseID)
		failed := b.IsError != nil && *b.IsError
		if call.name == "Bash" {
			// failed commands count too
			if cmd, _ := call.input["command"].(string); cmd != "" {
				if r := []rune(cmd); len(r) > maxCommandLen {
					cmd = string(r[:maxCommandLen]) + "..."
				}
				t.commands = append(t.commands, Command{Text: cmd, OK: !failed})
			}
			continue
		}
		if failed {
			continue
		}
		// tool_use_result is one per event: we use it only when there is a single result
		var raw json.RawMessage
		if results == 1 {
			raw = ev.ToolUseResult
		}
		t.changes = append(t.changes, buildChange(call, raw))
	}
}

// buildChange makes a FileChange from the call and, if present, tool_use_result.
func buildChange(call pendingCall, raw json.RawMessage) FileChange {
	in := call.input
	str := func(k string) string { s, _ := in[k].(string); return s }
	fc := FileChange{Tool: call.name, Path: str("file_path"), Kind: "edit"}
	if call.name == "NotebookEdit" {
		fc.Path = str("notebook_path")
	}

	var res struct {
		Type            string `json:"type"`
		Content         string `json:"content"`
		StructuredPatch []Hunk `json:"structuredPatch"`
	}
	hasRes := len(raw) > 0 && json.Unmarshal(raw, &res) == nil

	if call.name == "Write" {
		fc.Kind = "create"
		if hasRes && res.Type == "update" {
			fc.Kind = "update"
		}
		if hasRes && res.Type == "update" && res.StructuredPatch != nil {
			fc.Patch = res.StructuredPatch
		} else {
			content := str("content")
			if hasRes && res.Type == "create" {
				content = res.Content
			}
			fc.Patch = createHunk(content)
		}
		fc.Patch, fc.Truncated = truncatePatch(fc.Patch)
		return fc
	}

	if hasRes && res.StructuredPatch != nil {
		fc.Patch = res.StructuredPatch
	} else {
		fc.Patch = fallbackPatch(call)
	}
	fc.Patch, fc.Truncated = truncatePatch(fc.Patch)
	return fc
}

// splitLines splits the text into lines, without the empty element after the last \n.
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

func prefixed(prefix, s string) []string {
	lines := splitLines(s)
	for i := range lines {
		lines[i] = prefix + lines[i]
	}
	return lines
}

// createHunk: a single block {0,0,1,N} with all the lines "+".
func createHunk(content string) []Hunk {
	lines := prefixed("+", content)
	if len(lines) == 0 {
		return nil
	}
	return []Hunk{{OldStart: 0, OldLines: 0, NewStart: 1, NewLines: len(lines), Lines: lines}}
}

// fallbackPatch builds the patch from the input when tool_use_result is missing:
// blocks without line numbers, "-" for old_string and "+" for new_string.
func fallbackPatch(call pendingCall) []Hunk {
	in := call.input
	str := func(m map[string]any, k string) string { s, _ := m[k].(string); return s }
	block := func(oldS, newS string) Hunk {
		old, nw := prefixed("-", oldS), prefixed("+", newS)
		return Hunk{OldLines: len(old), NewLines: len(nw), Lines: append(old, nw...)}
	}
	switch call.name {
	case "Edit":
		return []Hunk{block(str(in, "old_string"), str(in, "new_string"))}
	case "MultiEdit":
		var out []Hunk
		edits, _ := in["edits"].([]any)
		for _, e := range edits {
			if m, ok := e.(map[string]any); ok {
				out = append(out, block(str(m, "old_string"), str(m, "new_string")))
			}
		}
		return out
	case "NotebookEdit":
		return []Hunk{block("", str(in, "new_source"))}
	}
	return nil
}

// truncatePatch cuts the patch to maxPatchChars (sum of the line lengths):
// removes the blocks from the end and shortens the last kept block.
func truncatePatch(p []Hunk) ([]Hunk, bool) {
	total := 0
	for _, h := range p {
		for _, l := range h.Lines {
			total += len([]rune(l))
		}
	}
	if total <= maxPatchChars {
		return p, false
	}
	var out []Hunk
	left := maxPatchChars
	for _, h := range p {
		if left <= 0 {
			break
		}
		kept := Hunk{OldStart: h.OldStart, OldLines: h.OldLines, NewStart: h.NewStart, NewLines: h.NewLines}
		for _, l := range h.Lines {
			r := []rune(l)
			if len(r) > left {
				if left > 0 {
					kept.Lines = append(kept.Lines, string(r[:left]))
				}
				left = 0
				break
			}
			kept.Lines = append(kept.Lines, l)
			left -= len(r)
		}
		out = append(out, kept)
	}
	return out, true
}
