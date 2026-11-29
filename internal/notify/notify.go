// Package notify decides when HobStack sends a system notification: when a project that has worked has stopped
// and when something new appears in "Needs you". The package holds only the logic (no system calls): it receives snapshots of the
// projects and returns the notifications to send; the native sending is in cmd/hobstack.
package notify

import (
	"fmt"
	"time"
)

// Quiet: how long a project must stay stopped to be "finished" (a pause between two agents does not count).
const Quiet = 60 * time.Second

// Gather: new items in Needs you appearing in this interval are gathered into a single notification.
const Gather = 10 * time.Second

// Item is an element of Needs you: a stable Key ("q:12", "a:5"...), Line = the card's short line.
type Item struct{ Key, Line string }

// Snapshot is a project's state at an observation.
type Snapshot struct {
	ProjectID int64
	Name      string
	Busy      bool // active run or a task an agent can take now
	TaskWork  bool // a run on a task is active now
	Done      int  // tasks Done now
	Needs     []Item
	Enabled   bool // the project's switch
}

// Note is a notification to send.
type Note struct {
	ProjectID   int64
	Title, Body string
}

// Settings are the global switches (Settings > App).
type Settings struct{ Done, Needs bool }

// project is the state tracked for a project.
type project struct {
	sawWork   bool      // at least one run on a task has run since the last "finished" notification
	doneStart int       // tasks Done at the last "finished" notification (or at the first observation)
	idleSince time.Time // since when it is stopped; zero = working
	seen      map[string]bool
	pending   []Item    // new items waiting to be gathered
	pendingAt time.Time // when the first element in pending appeared
	lastNeeds time.Time // last "needs you" notification sent
}

// Watcher keeps the state between observations. It is not safe for use from several goroutines.
type Watcher struct {
	state map[int64]*project
}

func NewWatcher() *Watcher {
	return &Watcher{state: map[int64]*project{}}
}

// Observe receives the snapshots of all projects and returns the notifications to send now.
// viewing says whether the user is looking at the project right now (then nothing is sent,
// but the state moves on, so old notifications do not come later).
func (w *Watcher) Observe(now time.Time, snaps []Snapshot, set Settings, viewing func(projectID int64) bool) []Note {
	var notes []Note
	present := map[int64]bool{}
	for _, s := range snaps {
		present[s.ProjectID] = true
		st := w.state[s.ProjectID]
		if st == nil {
			// first observation: what already exists is "seen", nothing is notified
			st = &project{seen: map[string]bool{}, doneStart: s.Done, sawWork: s.TaskWork}
			for _, it := range s.Needs {
				st.seen[it.Key] = true
			}
			if !s.Busy {
				st.idleSince = now
			}
			w.state[s.ProjectID] = st
			continue
		}
		quiet := !s.Enabled || (viewing != nil && viewing(s.ProjectID))
		if n, ok := st.needs(now, s, set.Needs && !quiet); ok {
			notes = append(notes, n)
		}
		if n, ok := st.finished(now, s, set.Done && !quiet); ok {
			notes = append(notes, n)
		}
	}
	// deleted projects leave the state
	for pid := range w.state {
		if !present[pid] {
			delete(w.state, pid)
		}
	}
	return notes
}

// needs tracks the new items in Needs you and gathers them for Gather seconds.
func (st *project) needs(now time.Time, s Snapshot, send bool) (Note, bool) {
	cur := map[string]bool{}
	for _, it := range s.Needs {
		cur[it.Key] = true
		if !st.seen[it.Key] {
			st.seen[it.Key] = true
			if len(st.pending) == 0 {
				st.pendingAt = now
			}
			st.pending = append(st.pending, it)
		}
	}
	// a closed item is no longer "seen" (if it returns it is new) and leaves pending
	for k := range st.seen {
		if !cur[k] {
			delete(st.seen, k)
		}
	}
	kept := st.pending[:0]
	for _, it := range st.pending {
		if cur[it.Key] {
			kept = append(kept, it)
		}
	}
	st.pending = kept
	if len(st.pending) == 0 || now.Sub(st.pendingAt) < Gather {
		return Note{}, false
	}
	items := st.pending
	st.pending = nil
	if !send {
		return Note{}, false
	}
	st.lastNeeds = now
	body := items[0].Line
	if len(items) > 1 {
		body = fmt.Sprintf("%d new items", len(items))
	}
	return Note{ProjectID: s.ProjectID, Title: s.Name + " needs you", Body: body}, true
}

// finished tracks the "working -> stopped" transition that lasts Quiet.
func (st *project) finished(now time.Time, s Snapshot, send bool) (Note, bool) {
	if s.Busy {
		st.idleSince = time.Time{}
		if s.TaskWork {
			st.sawWork = true
		}
		return Note{}, false
	}
	if st.idleSince.IsZero() {
		st.idleSince = now
	}
	if !st.sawWork || now.Sub(st.idleSince) < Quiet {
		return Note{}, false
	}
	done := s.Done - st.doneStart
	st.sawWork = false
	st.doneStart = s.Done
	if !send {
		return Note{}, false
	}
	// "needs you" right now for the same items: we no longer send "waiting" too
	if len(s.Needs) > 0 && !st.lastNeeds.IsZero() && now.Sub(st.lastNeeds) < Gather {
		return Note{}, false
	}
	title := s.Name + " finished"
	var body string
	if done > 0 {
		body = plural(done, "task done", "tasks done")
	}
	if len(s.Needs) > 0 {
		title = s.Name + " is waiting for you"
		if body != "" {
			body += " · "
		}
		body += plural(len(s.Needs), "needs you", "need you")
		// the items not yet gathered are counted here; "needs you" no longer comes for them either
		st.pending = nil
	}
	if body == "" {
		body = "The team stopped"
	}
	return Note{ProjectID: s.ProjectID, Title: title, Body: body}, true
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
