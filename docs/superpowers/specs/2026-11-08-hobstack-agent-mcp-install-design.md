# Agents request MCP servers for the project (install_mcp)

## Why
An agent needs an MCP server (browser, database, an API) and until now only the user could install it, from
Library > MCP. The user wants the agent to be able to ask for it, only for its own project.

## The user's decision
Every install goes through the user's approval in Needs you, even with Full autonomy: a local server starts a
program on the user's machine.

## What it does
- The MCP tool install_mcp (all agents, not the wizard / draft): name, description, command + args (local) or url
  (remote), secrets (the key names), reason. Validation as in Library (library.ValidateInput); "<hidden>" and ${DIR}
  in the command / url are refused.
- mcp_requests (migration 036). Max 5 open per project; an open request with the same name is not duplicated; a
  server already installed in the project = answer "already installed". A name that already exists in Library = the
  request enables that item (item_id, its command, not the agent's).
- Needs you (mcp-requests.js): the agent, the task, the description, the reason, the exact command / URL, fields for
  keys (optional; they can also be set later in Instructions > Library), Install / Decline. Install = the same path as
  Library > MCP > Add server (web.createMCP: tools/list probe for local, published item "You", installed and
  enabled only in the request's project); a failed probe = the message + "Install without test" after confirmation.
- The agent learns through a queued note (+ Kick): installed (the mcp__<name>__* tools from the next run) or declined.
  On the task: the events mcp_requested / mcp_installed / mcp_declined.
- POST /api/mcp-requests/{id}/install {secretValues, skipTest} and /decline; projectCard.mcpRequests counts in
  "N need you".

## Addendum (2026-11-11): direct install at the user's request from chat

A lead or a root (canAddAgents) in a run started from a user message in chat (requestOf, as for
create_recurring; Full autonomy does not count) installs the server directly, with no card in Needs you, if it needs no keys (only
the user provides their values). team.RequestMCP prepares the request under t.work, then calls, without the lock, the installer set by
web (SetMCPInstaller -> Server.installForAgent): a name from Library is only enabled in the project, otherwise createMCP with
the probe, as for Library > MCP > Add server. A failed probe (team.MCPTestError) = the request still goes to Needs you, with the reason,
so the user can install it without a test; other errors reach the agent. On the task: the mcp_installed event with the lead as actor.
The item created this way has MadeBy / MadeByAgentID = the lead and source_project_id = the project, set after publishing
(store.SetLibrarySourceProject; before that, Publish treats the item as the user's only with source 0).
The item's page in Library shows "Made by <agent> in <project>" (link to the project).
