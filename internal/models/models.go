// Package models holds the list of Claude models an agent can use.
// It is the single source: the server validates against it, and the UI gets it from /api/info.
package models

const (
	// GroupLatest: aliases that Claude Code always translates to the newest
	// version in the family (e.g. "opus" = the newest Opus).
	GroupLatest = "latest"
	// GroupPinned: exact IDs; the agent stays on the chosen version.
	GroupPinned = "pinned"
)

type Model struct {
	ID    string `json:"id"`    // what claude receives at --model
	Label string `json:"label"` // what the user sees
	Group string `json:"group"`
}

// All is the list shown in the UI, in this order. When a new model appears, you
// add it here (the exact ID, without a date suffix).
var All = []Model{
	{ID: "opus", Label: "Opus (latest)", Group: GroupLatest},
	{ID: "sonnet", Label: "Sonnet (latest)", Group: GroupLatest},
	{ID: "haiku", Label: "Haiku (latest)", Group: GroupLatest},
	{ID: "fable", Label: "Fable (latest)", Group: GroupLatest},

	{ID: "claude-fable-5-1", Label: "Fable 5.1", Group: GroupPinned},
	{ID: "claude-fable-5", Label: "Fable 5", Group: GroupPinned},
	{ID: "claude-opus-5-5", Label: "Opus 5.5", Group: GroupPinned},
	{ID: "claude-opus-5", Label: "Opus 5", Group: GroupPinned},
	{ID: "claude-opus-4-8", Label: "Opus 4.8", Group: GroupPinned},
	{ID: "claude-opus-4-7", Label: "Opus 4.7", Group: GroupPinned},
	{ID: "claude-opus-4-6", Label: "Opus 4.6", Group: GroupPinned},
	{ID: "claude-sonnet-5-5", Label: "Sonnet 5.5", Group: GroupPinned},
	{ID: "claude-sonnet-5", Label: "Sonnet 5", Group: GroupPinned},
	{ID: "claude-sonnet-4-6", Label: "Sonnet 4.6", Group: GroupPinned},
	{ID: "claude-haiku-4-5", Label: "Haiku 4.5", Group: GroupPinned},
}

// Valid tells whether the id is in the list.
func Valid(id string) bool {
	for _, m := range All {
		if m.ID == id {
			return true
		}
	}
	return false
}

// Efforts: the values claude accepts at --effort (claude --help, 2.1.337), from the lightest.
// An agent with no effort ("") gets no flag: Claude Code's default for the model.
var Efforts = []string{"low", "medium", "high", "xhigh", "max"}

// ValidEffort tells whether e is "" (the default) or one of Efforts.
func ValidEffort(e string) bool {
	if e == "" {
		return true
	}
	for _, x := range Efforts {
		if x == e {
			return true
		}
	}
	return false
}
