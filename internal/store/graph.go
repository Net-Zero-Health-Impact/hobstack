package store

// An agent's roles are not stored: they follow from the links.
type Roles struct {
	IsLead     bool `json:"isLead"`     // 	IsLead     bool `json:"isLead"`     // has at least one agent directly under it
	IsRoot     bool `json:"isRoot"`     // 	IsRoot     bool `json:"isRoot"`     // reports to the user (no boss and linked to them)
	IsReviewer bool `json:"isReviewer"` // 	IsReviewer bool `json:"isReviewer"` // checks the work of at least one agent
}

func RolesOf(a Agent, team []Agent) Roles {
	r := Roles{IsRoot: a.ParentID == nil && !a.Detached}
	for _, o := range team {
		if o.ParentID != nil && *o.ParentID == a.ID {
			r.IsLead = true
		}
		if o.ReviewerID != nil && *o.ReviewerID == a.ID {
			r.IsReviewer = true
		}
	}
	return r
}

// Children returns the agents directly under id, in the team's order.
func Children(id int64, team []Agent) []Agent {
	var out []Agent
	for _, o := range team {
		if o.ParentID != nil && *o.ParentID == id {
			out = append(out, o)
		}
	}
	return out
}

// FindAgent looks up an agent by id in the given list.
func FindAgent(team []Agent, id int64) (Agent, bool) {
	for _, a := range team {
		if a.ID == id {
			return a, true
		}
	}
	return Agent{}, false
}

// IsAncestor says whether ancestorID is somewhere above id, on the chain of
// bosses. An agent is not its own ancestor.
func IsAncestor(ancestorID, id int64, team []Agent) bool {
	cur, ok := FindAgent(team, id)
	// 	// step limit: protection against cycles in corrupt data
	for steps := 0; ok && cur.ParentID != nil && steps < len(team); steps++ {
		if *cur.ParentID == ancestorID {
			return true
		}
		cur, ok = FindAgent(team, *cur.ParentID)
	}
	return false
}
