package prompt

import (
	"fmt"
	"strings"

	"hobstack/internal/store"
)

// Limits of the index in the turn (spec: the project memory).
const (
	memoryIndexMax   = 40
	memoryIndexChars = 3000
	memoryMoreRoom   = 60 // room kept for the "... N more" row
)

// howMemory: the rule for all agents; the index comes in the turn, not here (the system prompt does not change with the memory).
const howMemory = `Project memory holds decisions and facts that every agent of this project must follow; it is listed in your turn. ` +
	`Follow it. Save to it with mcp__team__remember only what outlives this task: a general rule behind a send-back or a ` +
	`rejection, a decision the user made (in chat, when unblocking, in Decide), an architecture or convention choice. Use a ` +
	`short stable key (area.topic) and update the existing key instead of adding a near duplicate. Do not save task ` +
	`progress, file lists or anything already in the project's shared context. If an entry is wrong or outdated, update or ` +
	`forget it and say why. Give temporary facts (the state of a branch, work in progress, a temporary workaround) expires_in_days; ` +
	`keep rules and decisions permanent.`

// LessonsPrefix: the prefix of an agent's lessons keys (from feedback): "lessons.<normalized name, max 20>.".
func LessonsPrefix(agentName string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(agentName) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	seg := b.String()
	if len(seg) > 20 {
		seg = seg[:20]
	}
	seg = strings.TrimRight(seg, ".-")
	if seg == "" {
		seg = "agent"
	}
	return "lessons." + seg + "."
}

// ownLessonsFirst: locked, then the keys with the agent's prefix, then the rest, each group in the order received.
// agentName empty = the order received.
func ownLessonsFirst(entries []store.Memory, agentName string) []store.Memory {
	if agentName == "" {
		return entries
	}
	prefix := LessonsPrefix(agentName)
	var locked, own, rest []store.Memory
	for _, m := range entries {
		switch {
		case m.Locked:
			locked = append(locked, m)
		case strings.HasPrefix(m.Key, prefix):
			own = append(own, m)
		default:
			rest = append(rest, m)
		}
	}
	return append(append(locked, own...), rest...)
}

// MemoryIndex: the "Project memory" block in the turn, in the order received (store.ListMemory: locked, then recent),
// with the agent's lessons (LessonsPrefix) right after the locked ones.
// withTools = false for runs without the memory tools (brainstorming). Empty = "".
func MemoryIndex(entries []store.Memory, withTools bool, agentName string) string {
	if len(entries) == 0 {
		return ""
	}
	entries = ownLessonsFirst(entries, agentName)
	head, lines := memoryIndexLines(entries, withTools)
	var b strings.Builder
	b.WriteString(head)
	for _, l := range lines {
		b.WriteString(l)
	}
	if rest := len(entries) - len(lines); rest > 0 {
		fmt.Fprintf(&b, "\n- ... %d more", rest)
		if withTools {
			b.WriteString(": search with mcp__team__search_memory")
		}
	}
	return b.String()
}

// MemoryIndexShown: how many entries (the first ones, in the order received) go into the index in the turn of a run with tools.
// The Memory tab marks the others (agents find them only by searching).
func MemoryIndexShown(entries []store.Memory) int {
	_, lines := memoryIndexLines(entries, true)
	return len(lines)
}

// memoryIndexLines: the title and the rows that fit the limits (40 rows, 3000 characters with room for "N more").
func memoryIndexLines(entries []store.Memory, withTools bool) (string, []string) {
	head := "Project memory (decisions and facts saved by the team):"
	if withTools {
		head = "Project memory (decisions and facts saved by the team; read the full text with mcp__team__recall):"
	}
	size := len([]rune(head))
	var lines []string
	for _, m := range entries {
		if len(lines) == memoryIndexMax {
			break
		}
		meta := m.AuthorName
		if m.Locked {
			meta = "locked, " + meta
		}
		if m.TaskRef != "" {
			meta += ", " + m.TaskRef
		}
		line := fmt.Sprintf("\n- %s: %s (%s)", m.Key, m.Summary, meta)
		n := len([]rune(line))
		if size+n > memoryIndexChars-memoryMoreRoom {
			break
		}
		lines = append(lines, line)
		size += n
	}
	return head, lines
}
