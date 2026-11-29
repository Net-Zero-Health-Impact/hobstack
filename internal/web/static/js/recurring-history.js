import { api } from "./api.js";
import { el, toast, clock } from "./ui.js";
import { renderMarkdown } from "./md.js";
import { taskFilesView } from "./task-files.js";

// The state labels (as on the board); an archived run shows as "Deleted".
const STATUS = {
  queued: "Queued", in_progress: "In progress", review: "Review", blocked: "Blocked", done: "Done",
};
const PAGE = 20;
const EXCERPT = 300;

// day: "Oct 9 14:00" (local time)
function day(iso) {
  return new Date(iso).toLocaleDateString("en-US", { month: "short", day: "numeric" }) + " " + clock(iso);
}

// excerpt: the first paragraph of the report, max 300 characters
function excerpt(text) {
  const first = text.trim().split(/\n\s*\n/)[0].trim();
  return first.length > EXCERPT ? first.slice(0, EXCERPT).trimEnd() + "…" : first;
}

// recurringHistory: the Run history modal of a recurring task, over the board.
// - onClose(): closes (via the address); onEdit(rec): opens the task's form
// Returns { recurringId, refresh, destroy }; refresh reloads without losing what is expanded.
export function recurringHistory({ projectId, recurringId, onClose, onEdit }) {
  let destroyed = false;
  let rec = null;          // the task (recurringView)
  let counts = null;
  let runs = [];           // the loaded runs
  let more = false;
  let loadingMore = false;
  let seq = 0;             // an older load than the last one no longer writes the state
  let refreshTimer = null;
  const expanded = new Set(); // ids of the runs with the full report

  const titleId = "rh-title-" + recurringId;
  const title = el("h2", { class: "modal-title", id: titleId }, "Run history");
  const closeBtn = el("button", { type: "button", class: "modal-close", "aria-label": "Close", onclick: () => onClose() }, "×");
  const files = taskFilesView({ limit: 10 });
  const filesSection = el("section", { class: "modal-section rh-files", hidden: true },
    el("h3", { class: "rh-head" }, "Files"), files.el);
  const runsList = el("ul", { class: "rh-runs" });
  const moreBtn = el("button", { type: "button", class: "btn ghost small", hidden: true, onclick: loadMore }, "Load more");
  const runsSection = el("section", { class: "modal-section" }, el("h3", { class: "rh-head" }, "Runs"), runsList, moreBtn);
  const body = el("div", { class: "modal-body" }, el("p", { class: "hint" }, "Loading..."));
  const side = el("aside", { class: "modal-side", "aria-label": "Recurring task details" });
  const dialog = el("div", { class: "modal", role: "dialog", "aria-modal": "true", "aria-labelledby": titleId, tabindex: "-1" },
    el("div", { class: "modal-main" },
      // header like the task modal: crumbs with X, then the title
      el("div", { class: "modal-head" }, el("div", { class: "modal-head-main" },
        el("div", { class: "modal-crumbs" }, el("span", {}, "Recurring task"), el("span", { class: "grow" }), closeBtn), title)),
      body),
    side);
  const overlay = el("div", { class: "modal-overlay" }, dialog);
  let downOnOverlay = false;
  overlay.addEventListener("mousedown", (e) => { downOnOverlay = e.target === overlay; });
  overlay.addEventListener("click", (e) => { if (downOnOverlay && e.target === overlay) onClose(); });
  const onKey = (e) => { if (e.key === "Escape") { e.preventDefault(); onClose(); } };
  document.addEventListener("keydown", onKey);
  const prevOverflow = document.body.style.overflow;
  document.body.style.overflow = "hidden";
  document.body.append(overlay);
  dialog.focus();
  load();

  // load: the first page, the totals and the files. On refresh, the older runs already loaded
  // (via Load more) stay under the fresh page, so the list does not get cut under the user's eyes.
  async function load() {
    const my = ++seq;
    try {
      const [h, f] = await Promise.all([
        api(`/api/recurring/${recurringId}/history?limit=${PAGE}`),
        api(`/api/recurring/${recurringId}/files`),
      ]);
      if (destroyed || my !== seq) return;
      rec = h.recurring; counts = h.counts;
      const last = h.runs[h.runs.length - 1];
      const tail = last ? runs.filter((r) => r.id < last.id) : [];
      if (tail.length) runs = h.runs.concat(tail); // more stays that of the kept tail
      else { runs = h.runs; more = h.more; }
      files.show(f);
      filesSection.hidden = !f.files.length && !f.user.length;
      render();
    } catch (err) {
      if (destroyed || my !== seq) return;
      // after the first load, a transient error does not erase what is visible (only 404 means the task is gone)
      if (rec && err.status !== 404) { toast(`Could not refresh the history: ${err.message}`); return; }
      const msg = err.status === 404 ? "This recurring task no longer exists." : `Could not load the history: ${err.message}`;
      body.replaceChildren(el("p", { class: "hint" }, msg));
      side.replaceChildren();
    }
  }

  async function loadMore() {
    if (loadingMore || !runs.length) return;
    loadingMore = true;
    moreBtn.disabled = true;
    try {
      const h = await api(`/api/recurring/${recurringId}/history?limit=${PAGE}&before=${runs[runs.length - 1].id}`);
      if (destroyed) return;
      // a refresh finished in the meantime may have changed the list: we add only what is older than the last run
      const lastId = runs.length ? runs[runs.length - 1].id : Infinity;
      runs = runs.concat(h.runs.filter((r) => r.id < lastId));
      more = h.more;
      renderRuns();
    } catch (err) {
      toast(err.message);
    } finally {
      loadingMore = false;
      moreBtn.disabled = false;
    }
  }

  async function runNow() {
    try {
      const task = await api(`/api/recurring/${recurringId}/run`, { method: "POST" });
      toast("Created T-" + task.number, "ok");
      await load();
    } catch (err) {
      toast(err.message);
    }
  }

  function render() {
    title.textContent = rec.title;
    body.replaceChildren(filesSection, runsSection);
    renderRuns();
    renderSide();
  }

  function renderSide() {
    const parts = [`${counts.total} ${counts.total === 1 ? "run" : "runs"}`, `${counts.done} done`];
    if (counts.open) parts.push(`${counts.open} open`);
    if (counts.archived) parts.push(`${counts.archived} deleted`);
    const row = (label, value) => el("div", { class: "rh-side-row" }, el("span", { class: "hint" }, label), el("span", {}, value));
    // replaceChildren writes "null" for a null child: we filter the missing rows
    side.replaceChildren(...[
      row("Schedule", rec.scheduleText),
      row("Assignee", rec.assignee || "First stage"),
      row("Next run", rec.enabled ? day(rec.nextRunAt) : "Off"),
      rec.autoAccept ? row("Auto-accept", "On") : null,
      row("Runs", parts.join(" · ")),
      rec.lastNote ? el("p", { class: rec.lastNote.startsWith("Skipped") ? "hint" : "rec-error" }, rec.lastNote) : null,
      el("div", { class: "rh-side-actions" },
        el("button", { type: "button", class: "btn small", onclick: runNow }, "Run now"),
        el("button", { type: "button", class: "btn small", onclick: () => onEdit(rec) }, "Edit")),
    ].filter(Boolean));
  }

  function renderRuns() {
    if (!runs.length) {
      runsList.replaceChildren(el("li", { class: "hint" }, "No runs yet."));
    } else {
      runsList.replaceChildren(...runs.map(runRow));
    }
    moreBtn.hidden = !more;
  }

  function runRow(r) {
    const archived = r.status === "archived";
    const isOpen = expanded.has(r.id);
    const none = r.status === "done" || archived ? "No report." : "No report yet.";
    const report = !r.result ? el("p", { class: "hint rh-excerpt" }, none)
      : isOpen ? renderMarkdown(r.result) : el("p", { class: "rh-excerpt" }, excerpt(r.result));
    return el("li", { class: "rh-run" + (archived ? " archived" : "") },
      el("div", { class: "rh-run-head" },
        el("button", { type: "button", class: "rh-toggle", "aria-expanded": String(isOpen), disabled: !r.result,
          onclick: () => { if (isOpen) expanded.delete(r.id); else expanded.add(r.id); renderRuns(); } },
          el("span", { class: "rh-when" }, day(r.createdAt))),
        el("a", { class: "task-id", href: `#/p/${projectId}/tasks/${r.id}` }, r.ref),
        archived ? el("span", { class: "pill" }, "Deleted")
          : el("span", { class: `pill pill-task-${r.status}` }, STATUS[r.status] || r.status),
        el("span", { class: "hint" }, r.assignee),
        r.files ? el("span", { class: "task-meta", title: `${r.files} ${r.files === 1 ? "file" : "files"}` }, `📎 ${r.files}`) : null),
      report);
  }

  return {
    recurringId,
    // refresh: on the project's task events; several in a row are gathered into a single request
    refresh() {
      if (destroyed) return;
      clearTimeout(refreshTimer);
      refreshTimer = setTimeout(load, 1000);
    },
    destroy() {
      destroyed = true;
      clearTimeout(refreshTimer);
      document.removeEventListener("keydown", onKey);
      document.body.style.overflow = prevOverflow;
      overlay.remove();
    },
  };
}
