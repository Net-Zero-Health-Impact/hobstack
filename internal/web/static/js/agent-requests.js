import { api } from "./api.js";
import { el, avatar, kindOf, toast, effortLabel } from "./ui.js";

// agentRequestBox: a lead asks for a new agent ("Lead wants to add Quinn"), with
// the role, the model, the tools, the reason and the instructions (collapsed). Buttons:
// Approve, Dismiss. onDone is called after a successful action; on error
// (e.g. the name was taken in the meantime) a toast appears and the card stays.
export function agentRequestBox(r, { lead, onDone }) {
  const s = r.spec || {};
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
  const tools = (s.tools || []).length ? s.tools.join(", ") : "read only";
  const more = el("details", { class: "agent-request-more" },
    el("summary", {}, "Show instructions"),
    el("p", { class: "question-text" }, s.instructions || ""));
  return el("div", { class: "question agent-request" },
    el("div", { class: "question-head" }, lead ? avatar(lead.name, kindOf(lead), 20) : null,
      el("strong", {}, `${r.leadName || "A lead"} wants to add ${s.name}`),
      r.ref ? ` · ${r.ref}` : null),
    el("p", { class: "question-text" }, `${s.role} · ${s.model}${s.effort ? ` (${effortLabel(s.effort).toLowerCase()} effort)` : ""} · tools: ${tools}`),
    el("p", { class: "question-text" }, r.reason),
    more,
    el("div", { class: "actions" },
      act("Approve", "btn small primary", `/api/agent-requests/${r.id}/approve`),
      act("Dismiss", "btn small", `/api/agent-requests/${r.id}/dismiss`)));
}
