import { api } from "./api.js";
import { toast } from "./ui.js";

// moveAction: what it means to drop the task on the target column (same rules as team.MoveTask).
// target: "queued" | "done" | "stage:<id>" | null (the column does not accept cards).
// Returns { ok: true, label, needsReason } or { ok: false, why } (the reason for the user).
export function moveAction(t, target) {
  const ref = `T-${t.number}`;
  if (!target) return { ok: false, why: "Tasks get here only through the agents' work." };
  if (t.status === "archived") return { ok: false, why: `${ref} was deleted.` };
  if (t.status === "in_progress") return { ok: false, why: `An agent is working on ${ref}; wait for it to finish.` };
  if (target === "done") {
    if (t.status === "review") return { ok: true, label: "Accept" };
    if (t.status === "blocked") return { ok: true, label: "Accept" };
    if (t.status === "queued") return { ok: true, label: "Close" };
    return { ok: false, why: `${ref} is already done.` };
  }
  if (target === "queued") {
    if (t.status === "review") return { ok: true, label: "Send back", needsReason: true };
    if (t.status === "blocked") return { ok: true, label: "Unblock" };
    if (t.status === "done") return { ok: true, label: "Reopen", needsReason: true };
    // from a stage back onto the standard path, to the current assignee
    if (t.status === "queued" && t.stageId) return { ok: true, label: "Move" };
    if (t.status === "queued" && t.stopped) return { ok: true, label: "Resume" }; // stopped by the user
    return { ok: false, why: `${ref} is already queued.` };
  }
  if (target.startsWith("stage:")) {
    // into a stage: the first free agent there takes it; from Review / Done = sent back / reopened in the stage
    const id = Number(target.slice(6));
    if (t.status === "done") return { ok: true, label: "Reopen", needsReason: true };
    if (t.status === "review") return { ok: true, label: "Send back", needsReason: true };
    if (t.status === "blocked") return { ok: true, label: t.stageId === id ? "Unblock" : "Move" };
    if (t.status !== "queued") return { ok: false, why: `${ref} can't be moved there.` };
    if (t.stageId === id) return { ok: false, why: `${ref} is already here.` };
    return { ok: true, label: "Move" };
  }
  return { ok: false, why: "Tasks can't be moved there." };
}

// moveTask: asks for the reason if needed (askReason(label, t, opts) -> text or null on Cancel), then moves.
// opts.confirmUnblock: an Unblock first asks for confirmation, with an optional note for the agent
// (the card left on its column and "Move to…": an accidental drag in place unblocks nothing).
// Returns true if the move succeeded (the caller reloads the board).
export async function moveTask(t, target, askReason, opts = {}) {
  const a = moveAction(t, target);
  if (!a.ok) { toast(a.why); return false; }
  let reason = "";
  if (a.needsReason || (a.label === "Unblock" && opts.confirmUnblock)) {
    reason = await askReason(a.label, t, { optional: !a.needsReason });
    if (reason == null) return false;
  }
  try {
    await api(`/api/tasks/${t.id}/move`, { method: "POST", body: { to: target, reason } });
    return true;
  } catch (err) {
    toast(err.message);
    return false;
  }
}
