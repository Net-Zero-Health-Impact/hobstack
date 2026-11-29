package store

import "strings"

// Markers: the lines (numbered from 1) of the file's current version, changed by a task.
type Markers struct {
	Added    []int `json:"added"`
	Modified []int `json:"modified"`
	Deleted  []int `json:"deleted"` // the line before which something was deleted (len+1 = at the end)
}

// the bits of a line in the computation
const (
	markAdded    = 1
	markModified = 2
	markDeleted  = 4 // something was deleted right before the line
)

// FileMarkers applies in order the diff hunks of a file (a task's changes, already
// filtered by path) and returns the marked lines in the final version. exact=false when a hunk
// has no line numbers, is truncated, or a Write rewrote the file without hunks: then we
// cannot say where the lines are, so we return no markers.
func FileMarkers(changes []TaskChange) (Markers, bool) {
	var marks []uint8 // marks[i] = line i+1 of the current version; missing = unmarked
	for _, c := range changes {
		if c.Truncated || (c.Kind != "create" && len(c.Patch) == 0) {
			return Markers{Added: []int{}, Modified: []int{}, Deleted: []int{}}, false
		}
		// a change's hunks are in order; applied from bottom to top, the old positions stay valid
		for i := len(c.Patch) - 1; i >= 0; i-- {
			h := c.Patch[i]
			if h.OldStart == 0 && h.NewStart == 0 {
				return Markers{Added: []int{}, Modified: []int{}, Deleted: []int{}}, false
			}
			marks = applyHunk(marks, h)
		}
	}
	out := Markers{Added: []int{}, Modified: []int{}, Deleted: []int{}}
	for i, m := range marks {
		if m&markAdded != 0 {
			out.Added = append(out.Added, i+1)
		} else if m&markModified != 0 {
			out.Modified = append(out.Modified, i+1)
		}
		if m&markDeleted != 0 {
			out.Deleted = append(out.Deleted, i+1)
		}
	}
	return out, true
}

// applyHunk replaces in marks the hunk's old zone with the new lines, marked.
func applyHunk(marks []uint8, h Hunk) []uint8 {
	// the index of the first old line in the hunk. In structuredPatch (jsdiff, what Claude returns) a hunk
	// with only new lines (OldLines == 0) has OldStart = the line before which it goes in; {0,0,1,N} (createHunk) gives 0.
	pos := h.OldStart - 1
	if pos < 0 {
		pos = 0
	}
	for len(marks) < pos+h.OldLines+1 {
		marks = append(marks, 0) // the file is longer than what we know: unmarked lines
	}
	old := marks[pos : pos+h.OldLines]
	next := []uint8{}
	oi := 0      // the current old line in the hunk
	pending := 0 // "-" lines not yet replaced by a "+"
	carry := uint8(0)
	for _, l := range h.Lines {
		if l == "" || strings.HasPrefix(l, "\\") {
			continue
		}
		switch l[0] {
		case '-':
			if oi < len(old) {
				carry |= old[oi] & markDeleted // a deletion marker on the removed line passes down
			}
			oi++
			pending++
		case '+':
			m := uint8(markAdded)
			if pending > 0 {
				pending--
				m = markModified
			}
			// a line added by the task and replaced by the same task stays "added"
			if m == markModified && oi > 0 && oi-1 < len(old) && old[oi-1]&markAdded != 0 {
				m = markAdded
			}
			next = append(next, m|carry)
			carry = 0
		default: // context
			m := uint8(0)
			if oi < len(old) {
				m = old[oi]
			}
			oi++
			if pending > 0 {
				m |= markDeleted // lines were deleted without replacement, right before this line
				pending = 0
			}
			next = append(next, m|carry)
			carry = 0
		}
	}
	rest := marks[pos+h.OldLines:]
	if pending > 0 || carry != 0 {
		// deletion at the end of the hunk: the marker goes to the first line after it
		if len(rest) == 0 {
			rest = []uint8{0}
		}
		rest = append([]uint8{rest[0] | markDeleted | carry}, rest[1:]...)
	}
	out := make([]uint8, 0, len(marks)-h.OldLines+len(next))
	out = append(out, marks[:pos]...)
	out = append(out, next...)
	return append(out, rest...)
}
