import { api } from "./api.js";
import { el, avatar, kindOf, toast } from "./ui.js";
import { stuckAge } from "./stuck.js";
import { signInButton } from "./mcp-signin.js";

// accessBox: a tool refused to an agent ("Beacon was denied Bash" + the command); a refused skill has "Add <skill> to this project".
// Buttons: Enable Shell for <agent> (only if r.canEnableShell), Allow package installs
// (only if r.canEnablePackages), Open <agent>, Dismiss.
// With a prefix (r.kind "ask" or "command"): Allow "<prefix>" on T-N (or in this chat), Allow in this
// project (ask only, with Shell), Block (ask only), Enable Shell (only without Shell), Dismiss.
// onDone is called after a successful action; onOpen(href, event) as in stuckBox.
export function accessBox(r, { agent, projectId, onDone, onOpen }) {
  const name = r.agentName || "Agent";
  const buttons = [];
  const act = (label, cls, path) => {
    const b = el("button", { type: "button", class: cls, onclick: async () => {
      for (const x of buttons) x.disabled = true;
      try { await api(path, { method: "POST" }); await onDone?.(); }
      catch (err) { toast(err.message); for (const x of buttons) x.disabled = false; }
    } }, label);
    buttons.push(b);
    return b;
  };
  if (r.kind === "mcp_auth") {
    // a remote MCP server from Library that needs a sign-in: Connect starts this project's sign-in in the
    // browser; the card closes by itself after it (SSE "mcp_auth"). itemId 0 = the server is no longer in Library.
    return el("div", { class: "question access mcp-auth" },
      el("div", { class: "question-head" }, agent ? avatar(agent.name, kindOf(agent), 20) : null,
        el("strong", {}, `${r.server} needs you to sign in`),
        el("span", {}, (r.count > 1 ? ` (${r.count}×)` : "") + (r.ref ? ` · ${r.ref}` : ""))),
      el("p", { class: "question-text" },
        `${name} ran without it · `,
        el("span", { class: "stuck-age", "data-since": r.updatedAt }, stuckAge(r.updatedAt)), " ago"),
      el("div", { class: "actions" },
        r.itemId ? signInButton("Connect", "btn small primary", projectId, r.itemId, r.server, { accountName: r.accountName }) : null,
        act("Dismiss", "btn small", `/api/access/${r.id}/dismiss`)));
  }
  if (r.prefix) {
    // ask = the Ask rule (with Shell); command = a command outside the tools of an agent without Shell
    // by taskId, not by ref: a task missing from the project's list still gets the grant on the task
    const where = r.taskId ? `on ${r.ref || "this task"}` : "in this chat";
    return el("div", { class: "question access cmd-ask" },
      el("div", { class: "question-head" }, agent ? avatar(agent.name, kindOf(agent), 20) : null,
        el("span", { class: "label" }, r.kind === "ask" ? "COMMAND · ASK" : "COMMAND"),
        el("strong", {}, `${name} wants to run`),
        el("span", {}, (r.count > 1 ? ` (${r.count}×)` : "") + (r.ref ? ` · ${r.ref}` : ""))),
      el("p", { class: "question-text" }, el("code", {}, r.detail || r.prefix), " · ",
        el("span", { class: "stuck-age", "data-since": r.updatedAt }, stuckAge(r.updatedAt)), " ago"),
      el("div", { class: "actions" },
        act(`Allow "${r.prefix}" ${where}`, "btn small primary", `/api/access/${r.id}/allow-task`),
        r.kind === "ask" && r.hasShell ? act(`Allow "${r.prefix}" in this project`, "btn small", `/api/access/${r.id}/allow-project`) : null,
        r.kind === "ask" ? act("Block", "btn small", `/api/access/${r.id}/block-project`) : null,
        r.canEnableShell ? act(`Enable Shell for ${name}`, "btn small", `/api/access/${r.id}/enable-shell`) : null,
        act("Dismiss", "btn small", `/api/access/${r.id}/dismiss`)));
  }
  const href = `#/p/${projectId}/team/${r.agentId}`;
  if (r.skill) {
    // refused skill (comes with Claude Code or from elsewhere): resolved by installing the skill in the Library and in the project;
    // HobStack does not allow the Skill tool directly (a skill with allowed-tools would bypass the permissions)
    const add = r.skillItemId
      ? act(`Add "${r.skill}" to this project`, "btn small primary", `/api/access/${r.id}/install-skill`)
      : el("a", { class: "btn small primary", href: `#/library/skill/add?project=${projectId}&q=${encodeURIComponent(r.skill)}` },
        `Add "${r.skill}" to this project`);
    return el("div", { class: "question access" },
      el("div", { class: "question-head" }, agent ? avatar(agent.name, kindOf(agent), 20) : null,
        el("strong", {}, `${name} wanted the skill "${r.skill}"`),
        el("span", {}, (r.count > 1 ? ` (${r.count}×)` : "") + (r.ref ? ` · ${r.ref}` : ""))),
      el("p", { class: "question-text" },
        r.skillItemId ? "In your Library, not in this project · " : "Agents only get skills from the Library · ",
        el("span", { class: "stuck-age", "data-since": r.updatedAt }, stuckAge(r.updatedAt)), " ago"),
      el("div", { class: "actions" }, add,
        el("a", { class: "btn small", href, onclick: (e) => onOpen?.(href, e) }, `Open ${name}`),
        act("Dismiss", "btn small", `/api/access/${r.id}/dismiss`)));
  }
  return el("div", { class: "question access" },
    el("div", { class: "question-head" }, agent ? avatar(agent.name, kindOf(agent), 20) : null,
      el("strong", {}, `${name} was denied ${r.tool}`),
      el("span", {}, (r.count > 1 ? ` (${r.count}×)` : "") + (r.ref ? ` · ${r.ref}` : ""))),
    el("p", { class: "question-text" },
      r.detail ? el("code", {}, r.detail) : null,
      r.detail ? " · " : null,
      el("span", { class: "stuck-age", "data-since": r.updatedAt }, stuckAge(r.updatedAt)), " ago"),
    el("div", { class: "actions" },
      r.canEnableShell ? act(`Enable Shell for ${name}`, "btn small primary", `/api/access/${r.id}/enable-shell`) : null,
      r.canEnableWrite ? act(`Allow writing files for ${name}`, "btn small primary", `/api/access/${r.id}/enable-write`) : null,
      r.canEnablePackages ? act(`Allow package installs for ${name}`, "btn small primary", `/api/access/${r.id}/enable-packages`) : null,
      el("a", { class: "btn small", href, onclick: (e) => onOpen?.(href, e) }, `Open ${name}`),
      act("Dismiss", "btn small", `/api/access/${r.id}/dismiss`)));
}
