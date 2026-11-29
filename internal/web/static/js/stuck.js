import { api } from "./api.js";
import { el, avatar, kindOf, toast } from "./ui.js";

// stuckAge: how long the task has been stuck, short: "X min" (under 120 min), "X h" (under 48 h), otherwise "X d".
export function stuckAge(since) {
  const mins = Math.max(1, Math.round((Date.now() - new Date(since)) / 60000));
  if (mins < 120) return `${mins} min`;
  const hours = Math.floor(mins / 60);
  if (hours < 48) return `${hours} h`;
  return `${Math.floor(hours / 24)} d`;
}

// refreshStuckAges: updates the ages shown in root, without redrawing
// the boxes (an answer typed in the strip stays in place).
export function refreshStuckAges(root) {
  for (const span of root.querySelectorAll(".stuck-age[data-since]")) {
    span.textContent = stuckAge(span.dataset.since);
  }
}

// stuckBox: a task that no longer moves, with the responsible agent.
// onOpen(href, event) is called on click of "Open <agent>" (workspace opens the agent's panel on Details, in place).
export function stuckBox(s, { agent, projectId, onDone, onOpen }) {
  const why = s.kind === "orphan"
    ? "in progress but nothing is running · "
    : `waiting for ${s.agentName} to decide · `;
  const nudge = el("button", { type: "button", class: "btn small primary", onclick: async () => {
    nudge.disabled = true;
    try { await api(`/api/tasks/${s.taskId}/nudge`, { method: "POST" }); await onDone?.(); }
    catch (err) { toast(err.message); nudge.disabled = false; }
  } }, "Nudge again");
  const href = `#/p/${projectId}/team/${s.agentId}`;
  return el("div", { class: "question stuck" },
    el("div", { class: "question-head" }, agent ? avatar(agent.name, kindOf(agent), 20) : null,
      el("strong", {}, `${s.ref} · ${s.title}`)),
    el("p", { class: "question-text" }, why,
      el("span", { class: "stuck-age", "data-since": s.since }, stuckAge(s.since))),
    el("div", { class: "actions" }, nudge,
      el("a", { class: "btn small", href, onclick: (e) => onOpen?.(href, e) }, `Open ${s.agentName}`)));
}
