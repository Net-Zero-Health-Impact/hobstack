package team

import (
	"fmt"
	"regexp"
	"strings"
)

// Refusals of the Skill tool: claude allows plugin skills (Library) without allowed-tools on its own,
// but refuses those that come with Claude Code (e.g. claude-api) and those that give themselves tools through
// allowed-tools. We do not allow "Skill" in --settings: a skill with allowed-tools would bypass the permissions
// (verified with claude 2.1.328: an agent without Shell ran Bash through a skill). The card in Needs you proposes
// instead installing the skill in Library and in the project.

// skillField: the "skill" field of the JSON input; regex, not json, because the detail may be truncated (120 characters)
var skillField = regexp.MustCompile(`"skill"\s*:\s*"([^"\\]+)"`)

// SkillOfDenial: the skill's name from a refusal of the Skill tool (detail = the JSON input,
// {"skill":"claude-api"}); "" for other tools or an input without a name.
func SkillOfDenial(tool, detail string) string {
	if tool != "Skill" {
		return ""
	}
	m := skillField.FindStringSubmatch(detail)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(m[1])
}

// SkillDetail: the detail saved for a Skill refusal, without arguments: requests for the same skill are merged.
func SkillDetail(name string) string { return fmt.Sprintf(`{"skill":%q}`, name) }

// SkillBase: the name without the plugin prefix ("anthropic-skills:pdf" -> "pdf").
func SkillBase(name string) string {
	if i := strings.LastIndex(name, ":"); i >= 0 {
		return name[i+1:]
	}
	return name
}

// SkillAvailable: the skill name was installed in the project from Library. Closes the open Skill requests
// for it (any plugin prefix) and wakes the agents, once per agent and task.
func (t *Team) SkillAvailable(projectID int64, name string) error {
	t.work.Lock()
	reqs, err := t.st.ListOpenAccessRequests(projectID)
	if err != nil {
		t.work.Unlock()
		return err
	}
	msg := fmt.Sprintf("The skill %q is now installed in this project (added by the user). Use it with the Skill tool as \"hobstack-library:%s\" if you still need it.", name, name)
	woken := map[string]bool{}
	closed := false
	for _, r := range reqs {
		if SkillBase(SkillOfDenial(r.Tool, r.Detail)) != name || name == "" {
			continue
		}
		if err := t.st.DismissAccessRequest(r.ID); err != nil {
			t.work.Unlock()
			return err
		}
		closed = true
		key := fmt.Sprint(r.AgentID, "/", ptrVal(r.TaskID))
		if woken[key] {
			continue
		}
		woken[key] = true
		if err := t.wakeAgent(r, msg); err != nil {
			t.work.Unlock()
			return err
		}
	}
	t.work.Unlock()
	if closed {
		t.emit(projectID, "access", map[string]int64{})
		t.Kick(projectID)
	}
	return nil
}

func ptrVal(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}
