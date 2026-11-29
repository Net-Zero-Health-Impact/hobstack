# Idea: self-hosted admin for companies (teams of people)

Status: future idea, nothing implemented. It changes the "personal, NOT SaaS" direction only by
adding an optional server; the local client stays as it is now.

## What the user wants
- A company installs an admin on its own server and gives it to employees and teams.
- In the admin you create teams of people and send invitations; each person uses HobStack locally,
  connected with an account to the company's admin.
- Immediate reason: tests with people who work as a team on similar projects.

## Fixed rules
- The admin does NOT run anything on people's machines: it does not give commands, does not start tasks or
  runs. It only sets limits (per team / per person) and settings for teams or projects.
- Configuration flows down from the admin to the client; the client shows what changed, and permission
  changes are accepted by the user.
- Model accounts stay local, with each person: their own Claude account or a local model
  (e.g. Ollama). The admin does not hold or distribute credentials.
- What the client sends back is a company setting, by default "numbers only" (runs, cost, status).
  Code, chats and diffs do not leave unless the company explicitly chooses audit, and the client
  shows clearly what it sends.

## Proposed technical shape
- The same Go binary, another mode (e.g. `hobstack admin --listen ...`); SQLite or Postgres.
- Client <-> admin protocol versioned from day one (the server and the clients are updated separately).
- Authentication: at first email invitations with a token; SSO (Google, Microsoft, Okta) later.

## To verify
- Ollama: HobStack depends on the Claude Code CLI (stream-json, MCP, permissions). To verify whether
  Claude Code works with a compatible local endpoint (ANTHROPIC_BASE_URL) or whether a separate runner
  is needed; and whether local models can handle orchestration through tools (leads, tasks, review).

## Order
1. Team templates and rules as files (e.g. `.hobstack/team.json` + a rules file), stable and versioned
   format: exactly what the admin will distribute later. (Roadmap item 2.)
2. Tests with people, with git as the way to distribute templates.
3. Admin mode (teams, invitations, limits, template distribution, numbers sent back) only if
   the tests show it is needed.
