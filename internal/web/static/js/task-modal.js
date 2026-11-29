import { api, upload } from "./api.js";
import { el, avatar, clock, kindOf, toast, contextChip } from "./ui.js";
import { commandsView } from "./changes.js";
import { openFileView, shellTag, commitTag } from "./file-view.js";
import { flowView } from "./flow.js";
import { agentPicker } from "./agent-picker.js";
import { taskFilesView } from "./task-files.js";
import { renderMarkdown, changeStats, statBadge } from "./md.js";
import { decideBox, todoCopy } from "./decide.js";
import { attachMentions } from "./mentions.js";
import { onPasteFiles } from "./paste.js";

// Labels for task states (the pill in the modal header).
const STATUS = {
  queued: "Queued", in_progress: "In progress", review: "Review", blocked: "Blocked", done: "Done",
  archived: "Deleted",
};

// Above how many characters a bubble in the conversation is shown truncated.
const LONG_TEXT = 600;

// taskModal: a task's window opened over the board (address #/p/<id>/tasks/<taskId>).
// - project: the current project (agents, userDecides, userCanDecide, stuck); refresh(project) replaces it.
// - onClose(): called on Esc / click on the backdrop / x (the caller changes the address and calls destroy).
// - actions: the functions from workspace, so we do not duplicate requests:
//   taskAction(t, "accept"|"unblock"|"nudge"), decide(t, action, feedback, answers), assign(t, agentId),
//   assignable(stageId) -> agents, waitingOn(t) -> the name a task in review is waiting on,
//   openRecurring() -> closes the modal and opens the Recurring panel.
//   The actions return true if they succeeded.
// - initialTab: the starting tab (e.g. "flow"); missing = automatic choice on the first response.
// - flowOpen: Set of expanded Flow steps, taken over from the replaced modal (see flowView).
// Returns { el, taskId, refresh(project), tab(), flowOpen, destroy() }.
export function taskModal({ projectId, taskId, project, info = {}, onClose, actions, initialTab = null, flowOpen }) {
  let data = null;        // last GET /api/tasks/{id} response
  let seq = 0;            // number of the last request: an old response does not overwrite a newer one
  let destroyed = false;
  let reportOpen = false; // the long report stays expanded on refresh
  let descOpen = false;   // the long description stays expanded on refresh
  let filesKey = null;    // what was last drawn in the files summary
  let actionsKey = null;  // what was last drawn in the actions area
  let tab = initialTab;   // "conversation" | "history" | "commands" | "files" | "flow"; null = not chosen yet (chosen on the first response)
  let convKey = null;     // what was last drawn in the conversation
  let histKey = null;     // same for the history
  let chgCount = null;    // the changesCount for which the /changes data was loaded (null = not loaded)
  let chgSeq = 0;         // like seq, for the /changes request
  const commands = commandsView();
  let cmdCount = 0;       // commands run on the task (the Commands tab appears only with them)
  let modKey = null;      // the key (changes + sub-tasks) for which /modified was loaded (null = not loaded)
  let modSeq = 0;         // like seq, for the /modified request
  let modList = [];       // files modified by the task and its sub-tasks: the summary at the top and the list in the file modal
  let filesAll = false;   // files summary expanded ("N more files")
  // openFile: the file modal, with all modified files on the left
  const openFile = (f) => openFileView({ taskId, subTaskId: f.taskId, path: f.path, files: modList });
  let filesCount = null;  // filesCount (+ deleted) for which the Files tab was loaded (null = not loaded)
  let filesSeq = 0;       // like seq, for the Files request
  // Upload from the Files tab: after the response the task (filesCount) and the list are reloaded
  const filesView = taskFilesView({
    canUpload: () => data?.task?.status !== "archived",
    onUpload: uploadFiles,
  });
  async function uploadFiles(list) {
    const fd = new FormData();
    for (const f of list) fd.append("files", f);
    await upload(`/api/tasks/${taskId}/files`, fd);
    filesCount = null;
    await load();
  }
  let flowSeq = 0;        // like seq, for the Flow request
  let flowKey = null;     // last Flow response drawn (serialized)
  const flow = flowView({ projectId, open: flowOpen });
  let stats = new Map();  // path -> { added, removed, kind }: the badges in the report and conversation
  let topKey = null;      // same for description + feedback
  let reportKey = null;   // same for the report
  const expanded = new Set(); // bubbles with "Show more" open (key: type + at + from)

  const titleId = `task-modal-title-${taskId}`;
  const closeBtn = el("button", { type: "button", class: "modal-close", "aria-label": "Close", onclick: () => requestClose() }, "×");
  const head = el("div", { class: "modal-head-main" });
  // the body nodes stay in place between refreshes (scroll, tab, "Show more" are not lost);
  // only the content that changed is rewritten
  const todoBox = el("div", { class: "modal-top" });
  let todoKey = null;     // what was last drawn in the "Left for you" / "Your steps" box
  // Decide: the unanswered questions, when the user decides; the box (with the choices and the note) stays
  // in place until the questions change or the user no longer decides
  const decideSlot = el("div", { class: "modal-top" });
  let dbox = null;
  const topBox = el("div", { class: "modal-top" });
  const convPane = el("div", { class: "conv", id: `conv-${taskId}`, role: "tabpanel", hidden: true });
  const histPane = el("div", { id: `hist-${taskId}`, role: "tabpanel", hidden: true });
  const tabConv = el("button", { type: "button", class: "tab", role: "tab", "aria-controls": convPane.id, onclick: () => setTab("conversation") }, "Conversation");
  const tabHist = el("button", { type: "button", class: "tab", role: "tab", "aria-controls": histPane.id, onclick: () => setTab("history") }, "Activity");
  const cmdPane = el("div", { id: `cmd-${taskId}`, role: "tabpanel", hidden: true }, commands.el);
  const tabCmd = el("button", { type: "button", class: "tab", role: "tab", "aria-controls": cmdPane.id, hidden: true, onclick: () => setTab("commands") }, "Commands");
  const filesPane = el("div", { id: `files-${taskId}`, role: "tabpanel", hidden: true }, filesView.el);
  const tabFiles = el("button", { type: "button", class: "tab", role: "tab", "aria-controls": filesPane.id, onclick: () => setTab("files") }, "Files");
  const flowPane = el("div", { id: `flow-${taskId}`, role: "tabpanel", hidden: true }, flow.el);
  const tabFlow = el("button", { type: "button", class: "tab", role: "tab", "aria-controls": flowPane.id, onclick: () => setTab("flow") }, "Flow");
  const tabsSection = el("section", { class: "modal-section", hidden: true },
    el("div", { class: "modal-tabs", role: "tablist" }, tabHist, tabConv, tabCmd, tabFiles, tabFlow), convPane, histPane, cmdPane, filesPane, flowPane);
  // the comments form: created once, so the typed text is not lost on refresh.
  // When the user decides, it moves into the actions area and its text is also the feedback for Send back.
  const commentInput = el("textarea", { rows: 2, placeholder: "Reply to the agent...", "aria-label": "Comment" });
  const commentForm = el("form", { class: "comment-form", onsubmit: async (e) => {
    e.preventDefault();
    const text = commentInput.value.trim();
    if (!text) return;
    try {
      await api(`/api/tasks/${taskId}/comments`, { method: "POST", body: { text } });
      commentInput.value = "";
      setTab("conversation");
      load();
    } catch (err) { toast(err.message); }
  } }, commentInput, el("button", { type: "submit", class: "btn primary small" }, "Send"));
  // @ in a comment: the project files, the ones modified on the task first; paths relative to the folder of
  // the agent that receives the comment (the one who left the checklist items, otherwise the assignee)
  attachMentions(commentInput, commentForm, async (q) => {
    const to = (data?.todos || []).length && data.todosById ? data.todosById : data?.task.assigneeId;
    const res = await api(`/api/projects/${projectId}/code-files?q=${encodeURIComponent(q)}&task=${taskId}${to ? `&agent=${to}` : ""}`);
    return res.files;
  });
  // typing: above the comments, "Vex is working…" / "Vex is writing…" while the agent runs on the task
  // (only the type of the events in the run stream, not the content)
  const typingText = el("span", {});
  const typingLink = el("a", { class: "typing-link", hidden: true, onclick: (e) => {
    // plain click: the agent's chat next to the board; Cmd/Ctrl/middle click open the link to Team, as before
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0 || !data?.workingAgentId) return;
    e.preventDefault();
    actions.watchAgent(data.workingAgentId);
  } }, "Watch live");
  const typingBox = el("div", { class: "typing", hidden: true, "aria-live": "polite" },
    el("span", { class: "typing-dots", "aria-hidden": "true" }, el("i"), el("i"), el("i")), typingText, typingLink);
  let liveRunId = null, liveES = null, liveMode = "working";
  const reportBox = el("div", { class: "modal-top" });
  const filesBox = el("div", { class: "modal-top" }); // the first modified files, above the tabs
  const body = el("div", { class: "modal-body" }, el("p", { class: "hint" }, "Loading..."));
  const actionsBox = el("div", { class: "modal-actions", hidden: true });
  const side = el("aside", { class: "modal-side", "aria-label": "Task details" });
  // the assignee changes from the column (Queued / Blocked); while the list is open
  // the column is not redrawn, otherwise the search and the focus would be lost
  let sideLater = null;   // redraw postponed while the list is open
  const picker = agentPicker({
    onPick: (a) => data && actions.assign(data.task, a.id),
    onClose: () => { const f = sideLater; sideLater = null; f?.(); },
  });
  const copyBtn = el("button", { type: "button", class: "btn ghost small", onclick: copyLink }, "Copy link");
  const dialog = el("div", { class: "modal", role: "dialog", "aria-modal": "true", "aria-labelledby": titleId, tabindex: "-1" },
    el("div", { class: "modal-main" },
      el("div", { class: "modal-head" }, head),
      body, actionsBox),
    side);
  const overlay = el("div", { class: "modal-overlay" }, dialog);
  // Cmd+V with an image anywhere in the window (comment, note, ...): uploaded to Files, like Upload
  let pasting = false;
  onPasteFiles(dialog, async (list) => {
    if (pasting || destroyed) return;
    if (data?.task?.status === "archived") { toast("This task is deleted. Restore it to add files."); return; }
    pasting = true;
    toast(list.length === 1 ? `Uploading ${list[0].name}...` : `Uploading ${list.length} files...`, "ok");
    try {
      await uploadFiles(list);
      toast(list.length === 1 ? `Uploaded ${list[0].name} to Files` : `Uploaded ${list.length} files to Files`, "ok");
    } catch (err) {
      toast(err.message);
    } finally {
      pasting = false;
    }
  });
  // a click on the backdrop (not in the window) closes; mousedown so that a text selection
  // started in the window and ended on the backdrop does not close it
  let downOnOverlay = false;
  overlay.addEventListener("mousedown", (e) => { downOnOverlay = e.target === overlay; });
  overlay.addEventListener("click", (e) => { if (downOnOverlay && e.target === overlay) requestClose(); });

  const onKey = (e) => {
    if (e.key === "Escape") { e.preventDefault(); requestClose(); return; }
    if (e.key === "Tab") trapFocus(e);
  };
  document.addEventListener("keydown", onKey);
  const prevOverflow = document.body.style.overflow;
  document.body.style.overflow = "hidden"; // the page behind no longer scrolls
  document.body.append(overlay);
  dialog.focus();
  load();

  // copyLink: the task's address in the clipboard (opens the modal directly)
  async function copyLink() {
    const url = `${location.origin}${location.pathname}#/p/${projectId}/tasks/${taskId}`;
    try {
      await navigator.clipboard.writeText(url);
      copyBtn.textContent = "Copied";
    } catch {
      copyBtn.textContent = "Copy failed";
    }
    setTimeout(() => { if (!destroyed) copyBtn.textContent = "Copy link"; }, 1500);
  }

  // requestClose: unsent feedback is not lost silently
  function requestClose() {
    if ((commentInput.value.trim() || dbox?.dirty()) && !confirm("Discard your unsent text?")) return;
    onClose();
  }

  // whenText: "HH:MM" for today, otherwise short date + time ("Sep 30 14:02")
  function whenText(iso) {
    const d = new Date(iso);
    if (d.toDateString() === new Date().toDateString()) return clock(iso);
    return `${d.toLocaleDateString("en-US", { month: "short", day: "numeric" })} ${clock(iso)}`;
  }

  // trapFocus: Tab stays in the window (aria-modal)
  function trapFocus(e) {
    const items = Array.from(dialog.querySelectorAll("button, select, textarea, input, a[href], [tabindex]:not([tabindex='-1'])"))
      .filter((n) => !n.disabled && n.offsetParent !== null);
    if (!items.length) return;
    const first = items[0], last = items[items.length - 1];
    if (!dialog.contains(document.activeElement) || document.activeElement === dialog) {
      e.preventDefault();
      (e.shiftKey ? last : first).focus();
    } else if (e.shiftKey && document.activeElement === first) {
      e.preventDefault(); last.focus();
    } else if (!e.shiftKey && document.activeElement === last) {
      e.preventDefault(); first.focus();
    }
  }

  async function load() {
    const my = ++seq;
    let res;
    try {
      res = await api(`/api/tasks/${taskId}`);
    } catch (err) {
      if (destroyed || my !== seq) return;
      // on a failed refresh (e.g. server restarted) we keep what was drawn
      if (!data) showMissing(err.message);
      return;
    }
    if (destroyed || my !== seq) return;
    if (res.task.projectId !== projectId) { showMissing("Not found"); return; }
    data = res;
    render();
  }

  function showMissing(msg) {
    head.replaceChildren(el("div", { class: "modal-crumbs" }, el("span", { class: "grow" }), closeBtn), el("h2", { id: titleId, class: "modal-title" }, "Task not found"));
    side.replaceChildren();
    body.replaceChildren(el("p", { class: "hint" }, msg === "Not found" || /not found/i.test(msg) ? "This task does not exist (anymore)." : msg));
    actionsBox.hidden = true;
    actionsBox.replaceChildren();
    actionsKey = null;
    decideSlot.replaceChildren();
    dbox = null;
    todoKey = topKey = histKey = convKey = reportKey = flowKey = filesKey = null;
    chgCount = null; // on the next success everything is reloaded
  }

  function render() {
    const t = data.task;
    const agent = project.agents.find((a) => a.id === t.assigneeId);
    // a stage with no free agent: the assignee is only a placeholder (as on the board card)
    const queuedInStage = !!t.stageId && t.status === "queued";
    const who = queuedInStage ? "" : (data.assignee || agent?.name || "");
    const waiting = t.status === "review" ? actions.waitingOn(t) : null;
    const stuck = (project.stuck || []).some((s) => s.taskId === t.id);
    head.replaceChildren(
      el("div", { class: "modal-crumbs" },
        el("span", {}, project.name || "Project"), el("span", { class: "crumb-sep", "aria-hidden": "true" }, "/"),
        el("span", { class: "task-id" }, `T-${t.number}`),
        el("span", { class: "grow" }), copyBtn, closeBtn),
      el("h2", { id: titleId, class: "modal-title" }, t.title));
    renderSide(t, agent, who, waiting, stuck, queuedInStage);

    // first we remove "Loading..." and put in the stable nodes
    if (!body.contains(tabsSection)) body.replaceChildren(decideSlot, todoBox, topBox, reportBox, filesBox, tabsSection, typingBox, commentForm);
    // deleted task: no comments (the server refuses them, the agent no longer works on it); Restore is in the actions area
    // when the user decides, the note in the action area replaces the comments (it goes with Accept / Send back)
    commentForm.style.display = t.status === "archived" || userDecides(t) ? "none" : "";
    syncTyping();

    const topNow = JSON.stringify([t.description, t.feedback]);
    if (topNow !== topKey) {
      topKey = topNow;
      // native replaceChildren writes null as text: we filter out the missing sections
      topBox.replaceChildren(...[
        el("section", { class: "modal-section" },
          el("h3", {}, "Description"),
          t.description ? collapsible(t.description, null, () => descOpen, (v) => { descOpen = v; }) : el("p", { class: "hint" }, "No description.")),
        t.feedback ? el("section", { class: "modal-section" },
          el("h3", {}, "Feedback"), el("div", { class: "modal-text" }, renderMarkdown(t.feedback))) : null,
      ].filter(Boolean));
    }
    tabsSection.hidden = false;
    // comments reach the one who left the items (may be a different agent than the current assignee)
    const replyTo = (data.todos || []).length && data.todosBy ? data.todosBy : who;
    commentInput.placeholder = `Reply to ${replyTo || "the agent"}...`;
    renderTodos();
    if (tab === null) tab = (data.conversation || []).length ? "conversation" : "history";
    tabConv.replaceChildren(...["Conversation", (data.conversation || []).length ? el("span", { class: "count" }, data.conversation.length) : null].filter(Boolean));
    renderHistory(data.events || []);
    renderConversation();
    applyTab();
    renderReport();
    renderFiles();
    renderActions(t, stuck);
  }

  // renderTodos: "Left for you" with a checklist (title and texts by content, from todoCopy; steps have the label "step");
  // a click ticks / unticks on the server
  function renderTodos() {
    const list = data.todos || [];
    const archived = data.task.status === "archived"; // deleted task: the ticks are read-only
    const mine = userDecides(data.task);
    const key = JSON.stringify([data.todosBy, archived, mine, list.map((x) => [x.position, x.text, x.kind, !!x.doneAt])]);
    if (key === todoKey) return;
    todoKey = key;
    if (!list.length) { todoBox.replaceChildren(); return; }
    const done = list.filter((x) => x.doneAt).length;
    const who = data.todosBy || data.assignee || "The agent";
    const copy = todoCopy(list, who, { mine, archived });
    todoBox.replaceChildren(el("section", { class: "left-for-you" },
      el("div", { class: "lfy-head" }, el("span", { class: "dot", style: "background:var(--amber)" }),
        el("strong", {}, copy.title), el("span", { class: "hint" }, copy.head),
        el("span", { class: "grow" }), el("span", { class: "lfy-count" }, `${done} of ${list.length}`)),
      el("div", { class: "lfy-list" }, list.map((x) => {
        const box = el("input", { type: "checkbox", checked: !!x.doneAt, disabled: archived, onchange: async () => {
          box.disabled = true;
          try { await api(`/api/tasks/${taskId}/todos/${x.position}`, { method: "PUT", body: { done: box.checked } }); load(); }
          catch (err) { box.checked = !box.checked; toast(err.message); }
          box.disabled = false;
        } });
        return el("label", { class: "check lfy-item" + (x.doneAt ? " done" : "") }, box, el("span", {}, x.text),
          x.kind === "step" ? el("span", { class: "lfy-tag" }, "step") : null);
      })),
      el("p", { class: "hint" }, copy.foot)));
  }

  // collapsible: long markdown text, cut to a few lines with "Show more" (state via get/set)
  function collapsible(text, withStats, get, set) {
    const box = el("div", { class: "modal-text" }, renderMarkdown(text, withStats));
    if (text.length < 520) return box;
    const btn = el("button", { type: "button", class: "more-btn" });
    const paint = () => {
      box.classList.toggle("collapsed", !get());
      btn.textContent = get() ? "Show less" : "Show more";
      btn.setAttribute("aria-expanded", String(get()));
    };
    btn.addEventListener("click", () => { set(!get()); paint(); });
    paint();
    return el("div", { class: "modal-section" }, box, btn);
  }

  // renderSide: the right column: the state and who is involved (redrawn on every refresh)
  function renderSide(t, agent, who, waiting, stuck, queuedInStage) {
    if (picker.isOpen()) { sideLater = () => renderSide(t, agent, who, waiting, stuck, queuedInStage); return; }
    const byId = new Map(project.agents.map((a) => [a.id, a]));
    const person = (name, a) => el("span", { class: "side-value" }, avatar(name, a ? kindOf(a) : "user", 26), name);
    const reviewer = agent?.reviewerId ? byId.get(agent.reviewerId) : null;
    const creator = t.byUser ? null : byId.get(t.creatorId);
    const parent = t.parentTaskId ? (project.tasks || []).find((x) => x.id === t.parentTaskId) : null;
    const rows = [];
    const row = (label, value) => { if (value) rows.push(el("span", { class: "side-label" }, label), value); };
    const stageText = data.stage ? `queued in ${data.stage}` : "queued in stage";
    const canAssign = t.status === "queued" || t.status === "blocked";
    const choices = canAssign ? actions.assignable(t.stageId) : [];
    if (choices.length) {
      picker.update({ label: queuedInStage ? stageText : who || "Unassigned", agent: queuedInStage ? null : agent, choices, currentId: queuedInStage ? 0 : t.assigneeId });
      row("Assignee", picker.el);
    } else {
      row("Assignee", queuedInStage
        ? el("span", { class: "side-value hint" }, stageText)
        : who ? person(who, agent) : el("span", { class: "side-value hint" }, "Unassigned"));
    }
    row("Reviewer", reviewer ? person(reviewer.name, reviewer) : null);
    row("Reporter", t.byUser ? person("You", null) : creator ? person(creator.name, creator) : null);
    row("Waiting on", waiting ? el("span", { class: "side-value", style: "color:var(--amber)" }, waiting) : null);
    row("Stage", data.stage && !queuedInStage ? el("span", { class: "side-value" }, data.stage) : null);
    row("Parent", parent ? el("span", { class: "side-value" },
      el("a", { href: `#/p/${projectId}/tasks/${parent.id}` }, el("span", { class: "task-id" }, `T-${parent.number}`), " ", parent.title)) : null);
    row("From", t.fromProject ? el("span", { class: "side-value" }, el("span", { class: "dot", style: "background:var(--teal)" }), t.fromProject) : null);
    row("Recurring", data.recurring ? el("span", { class: "side-value" },
      el("button", { type: "button", class: "link-btn", onclick: () => actions.openRecurring() }, data.recurring.title)) : null);
    row("Files", data.changesCount || modList.length ? el("span", { class: "side-value" },
      el("button", { type: "button", class: "link-btn", onclick: () => filesBox.scrollIntoView({ block: "nearest" }) }, filesLabel())) : null);
    if (t.sendBacks) row("Sent back", el("span", { class: "side-value" }, `${t.sendBacks}\u00d7`));
    // consumption of the runs on the task (all the agents that worked on it)
    const u = data.usage || {};
    const modelOf = (id) => (info.models || []).find((m) => m.id === id)?.label.replace(/ \(latest\)$/, "") || id;
    row("Model", agent?.model ? el("span", { class: "side-value" }, modelOf(agent.model)) : null);
    row("Duration", u.seconds > 0 ? el("span", { class: "side-value", title: `${u.runs} ${u.runs === 1 ? "run" : "runs"}; time the agents spent working` }, duration(u.seconds)) : null);
    row("Cost", u.costUsd > 0 ? el("span", { class: "side-value side-cost" }, `$${u.costUsd.toFixed(2)}`,
      u.tokens > 0 ? el("span", { class: "hint" }, `${compactTokens(u.tokens)} tokens`) : null) : null);
    // context of the last finished run on the task (hidden while unknown)
    const ctx = data.context || {};
    row("Context", ctx.tokens > 0 ? el("span", { class: "side-value" },
      contextChip(ctx.tokens, ctx.window, project.contextLimit || 0, "Tokens the last run on this task carried into each turn.", true)) : null);
    const when = (iso) => {
      const d = new Date(iso);
      return `${d.toLocaleDateString("en-US", { month: "short", day: "numeric" })}, ${clock(iso)}`;
    };
    side.replaceChildren(
      el("div", { class: "side-status" },
        el("span", { class: `pill pill-task-${t.status}` }, STATUS[t.status] || t.status),
        stuck ? el("span", { class: "badge-stuck", title: "No one is moving this task" }, "stuck") : null,
        (data.todos || []).some((x) => !x.doneAt)
          ? el("span", { class: "side-waiting" }, `Waiting on you \u00b7 ${(data.todos || []).filter((x) => x.doneAt).length} of ${data.todos.length}`) : null),
      el("div", { class: "side-rows" }, rows),
      el("div", { class: "side-foot" },
        el("span", {}, "Created " + when(t.createdAt)),
        t.updatedAt && t.updatedAt !== t.createdAt ? el("span", {}, (t.status === "done" ? "Resolved " : "Updated ") + when(t.updatedAt)) : null));
  }

  // filesLabel: "11 files +437 −16" from the loaded files (or only the number of changes)
  function filesLabel() {
    if (!modList.length) return `${data.changesCount} ${data.changesCount === 1 ? "change" : "changes"}`;
    let added = 0, removed = 0;
    for (const f of modList) { added += f.added; removed += f.removed; }
    return el("span", { class: "md-stat" }, `${modList.length} ${modList.length === 1 ? "file" : "files"}\u00a0`, statBadge({ added, removed }));
  }

  // renderFiles: the modified files (and those of sub-tasks), above the tabs; click = file modal.
  // The first 3 are shown; "N more files" expands all of them.
  function renderFiles() {
    const list = [...modList].sort((a, b) => (b.added + b.removed) - (a.added + a.removed));
    const key = JSON.stringify([filesAll, list.map((f) => [f.taskId, f.path, f.added, f.removed])]);
    if (key === filesKey) return;
    filesKey = key;
    if (!list.length) { filesBox.replaceChildren(); return; }
    const shown = filesAll ? list : list.slice(0, 3);
    const more = list.length - 3;
    const toggle = () => { filesAll = !filesAll; renderFiles(); };
    filesBox.replaceChildren(el("section", { class: "modal-section" },
      el("div", { class: "files-head" }, "Changes \u00b7 ", filesLabel()),
      el("div", { class: "files-box" },
        shown.map((f) => el("button", { type: "button", class: "files-box-row", onclick: () => openFile(f), title: f.path },
          el("span", { class: "fb-dir" }, f.path.includes("/") ? f.path.slice(0, f.path.lastIndexOf("/") + 1) : ""),
          el("span", { class: "fb-name" }, f.path.slice(f.path.lastIndexOf("/") + 1)),
          el("span", { class: "grow" }),
          f.taskId !== taskId ? el("span", { class: "modified-ref fb-ref" }, f.ref) : null,
          f.shell ? shellTag() : null,
          f.commit ? commitTag() : null,
          statBadge({ added: f.added, removed: f.removed, kind: f.created ? "create" : "edit" }))),
        more > 0 ? el("button", { type: "button", class: "files-box-row files-box-more", onclick: toggle },
          filesAll ? "Show less" : `${more} more ${more === 1 ? "file" : "files"}`) : null)));
  }

  function renderReport() {
    const result = data.task.result || "";
    if (result === reportKey) return;
    reportKey = result;
    reportBox.replaceChildren(...(result ? [reportNode(result)] : []));
  }

  function setTab(name) {
    tab = name;
    applyTab();
  }

  function applyTab() {
    if (tab === "commands" && tabCmd.hidden && chgCount !== null) tab = "history"; // without commands, the tab does not exist
    const names = ["conversation", "history", "commands", "files", "flow"];
    const tabs = [tabConv, tabHist, tabCmd, tabFiles, tabFlow];
    const panes = [convPane, histPane, cmdPane, filesPane, flowPane];
    names.forEach((n, i) => {
      const on = tab === n;
      tabs[i].setAttribute("aria-selected", String(on));
      tabs[i].tabIndex = on ? 0 : -1;
      panes[i].hidden = !on;
    });
    syncChanges();
    syncModified();
    syncFiles();
    syncFlow();
  }

  // syncModified: /modified (files of the task and of its sub-tasks) is requested when the task's
  // changes or the state of the sub-tasks changed (a finishing sub-task has written its files)
  async function syncModified() {
    if (!data) return;
    const subs = [];
    const walk = (id) => {
      for (const x of project.tasks || []) {
        if (x.parentTaskId === id && x.id !== id && !subs.some((y) => y.id === x.id)) { subs.push(x); walk(x.id); }
      }
    };
    walk(taskId);
    if (!data.changesCount && !subs.length) { modList = []; modKey = null; return; }
    const key = JSON.stringify([data.changesCount, subs.map((x) => [x.id, x.status])]);
    if (key === modKey) return;
    const my = ++modSeq;
    try {
      const res = await api(`/api/tasks/${taskId}/modified`);
      if (destroyed || my !== modSeq) return;
      modKey = key;
      modList = res.files || [];
      render(); // the summary and the right column (Files), with the new list
    } catch {
      if (destroyed || my !== modSeq) return;
      modKey = null; // on the next refresh it is tried again
    }
  }

  // syncFlow: while the tab is open, the tree is requested on every drawing of the modal
  // (a sub-task can change without the current task moving)
  async function syncFlow() {
    if (tab !== "flow" || !data) return;
    const my = ++flowSeq;
    try {
      const res = await api(`/api/tasks/${taskId}/flow`);
      if (destroyed || my !== flowSeq) return;
      // the tree is redrawn only if it changed (focus and scroll stay)
      const key = JSON.stringify(res);
      if (key !== flowKey) {
        flowKey = key;
        flow.show(res);
      }
    } catch (err) {
      if (destroyed || my !== flowSeq) return;
      flowKey = null;
      flow.error(err.message);
    }
  }

  // syncFiles: the Files tab is always visible (the user can upload files);
  // /files is requested when the tab is open and filesCount changed
  async function syncFiles() {
    if (!data) return;
    // the key includes deletion: on a deleted task Upload disappears
    const count = `${data.filesCount || 0}:${data.task.status === "archived"}`;
    if (tab !== "files" || count === filesCount) return;
    const my = ++filesSeq;
    try {
      const res = await api(`/api/tasks/${taskId}/files`);
      if (destroyed || my !== filesSeq) return;
      filesCount = count;
      filesView.show(res);
    } catch (err) {
      if (destroyed || my !== filesSeq) return;
      filesCount = null;
      filesView.error(err.message);
    }
  }

  // syncChanges: /changes is requested only when changesCount (from GET /api/tasks/{id}) differs from the loaded one;
  // and with another tab open, when there are changes (the report and the conversation show +N −M next to files)
  async function syncChanges() {
    if (!data) return;
    const count = data.changesCount;
    if (!count) { tabCmd.hidden = true; return; }
    if (count === chgCount) return;
    const my = ++chgSeq;
    try {
      const res = await api(`/api/tasks/${taskId}/changes`);
      if (destroyed || my !== chgSeq) return;
      chgCount = count;
      stats = changeStats(res, (path) => openFile({ path, taskId }));
      convKey = reportKey = null; // it is redrawn with the new badges
      render(); // the conversation, the report, the summary and the right column, with the new statistics
      cmdCount = commands.show(res);
      tabCmd.hidden = !cmdCount;
      tabCmd.replaceChildren("Commands", cmdCount ? el("span", { class: "tab-count" }, ` (${cmdCount})`) : "");
      if (tab === "commands" && !cmdCount) setTab("history");
    } catch (err) {
      if (destroyed || my !== chgSeq) return;
      chgCount = null; // on the next refresh it is tried again
      commands.error(err.message);
    }
  }

  function renderHistory(events) {
    const key = events.map((ev) => `${ev.at}|${ev.text}`).join("\n");
    if (key === histKey) return;
    histKey = key;
    histPane.replaceChildren(el("ol", { class: "history" }, ...events.map((ev) => el("li", {},
      el("time", { datetime: ev.at, title: new Date(ev.at).toLocaleString() }, whenText(ev.at)),
      el("span", {}, ev.text)))));
  }

  // syncTyping: starts / stops listening to the run working on the task and updates the indicator
  function syncTyping() {
    const agent = data.workingAgentId ? (project.agents || []).find((a) => a.id === data.workingAgentId) : null;
    const runId = data.working && agent?.activeRunId ? agent.activeRunId : null;
    if (runId !== liveRunId) {
      liveES?.close();
      liveES = null;
      liveRunId = runId;
      liveMode = "working";
      if (runId) {
        liveES = new EventSource(`/api/runs/${runId}/events`);
        liveES.onmessage = (msg) => {
          let ev;
          try { ev = JSON.parse(msg.data); } catch { return; }
          if (ev.type === "app_done" || ev.type === "result") { liveES?.close(); liveES = null; liveRunId = null; paintTyping(); return; }
          if (ev.type !== "assistant") return;
          const blocks = ev.message?.content || [];
          if (blocks.some((b) => b.type === "tool_use")) liveMode = "working";
          else if (blocks.some((b) => b.type === "text" && b.text.trim())) liveMode = "writing";
          paintTyping();
        };
      }
    }
    paintTyping();
  }

  // paintTyping: the indicator text; after your comment, until the agent starts, "will see your comment soon"
  function paintTyping() {
    const items = data.conversation || [];
    const lastItem = items[items.length - 1];
    let text = "";
    if (liveRunId) text = `${data.working} is ${liveMode === "writing" ? "writing" : "working"}`;
    else if (lastItem && lastItem.from === "You" && lastItem.kind === "comment") {
      const who = data.todosBy || data.assignee;
      if (who) text = `${who} will see your comment soon`;
    }
    typingText.textContent = text;
    typingLink.hidden = !liveRunId || !data.workingAgentId;
    if (data.workingAgentId) typingLink.href = `#/p/${projectId}/team/${data.workingAgentId}`;
    typingBox.hidden = !text;
    typingBox.classList.toggle("waiting", !liveRunId);
  }

  // renderConversation: redrawn only when the number of items, the last
  // moment or who is working changes (so "Show more" and the scroll stay)
  function renderConversation() {
    const items = data.conversation || [];
    const last = items.length ? items[items.length - 1].at : "";
    const key = `${items.length}|${last}|${data.working || ""}|${data.workingAgentId || 0}`;
    if (key === convKey) return;
    convKey = key;
    const nodes = items.map(bubble);
    if (!items.length && !data.working) nodes.push(el("p", { class: "hint" }, "No conversation recorded for this task."));
    // who is working now shows in the indicator above the comments (typingBox)
    convPane.replaceChildren(...nodes);
  }

  // bubble: a message in the conversation; "You" on the right, header "from → to · time"
  function bubble(it, idx) {
    const from = it.from || "?";
    const a = project.agents.find((x) => x.name === from);
    const key = `${it.type}|${it.kind || ""}|${it.at}|${from}|${it.to || ""}|${it.runId || ""}|${idx}`;
    const long = it.text.length > LONG_TEXT;
    const text = el("div", { class: "conv-text" });
    const more = long ? el("button", { type: "button", class: "btn small conv-more" }) : null;
    const paint = () => {
      const open = expanded.has(key);
      text.replaceChildren(renderMarkdown(long && !open ? it.text.slice(0, LONG_TEXT).trimEnd() + "…" : it.text, stats));
      if (more) {
        more.textContent = open ? "Show less" : "Show more";
        more.setAttribute("aria-expanded", String(open));
      }
    };
    if (more) {
      more.addEventListener("click", () => {
        if (expanded.has(key)) expanded.delete(key); else expanded.add(key);
        paint();
      });
    }
    paint();
    const showTo = it.type === "event" && it.to;
    return el("div", { class: `conv-msg${from === "You" ? " me" : ""}` },
      el("div", { class: "conv-head" },
        avatar(from, a ? kindOf(a) : "user", 20),
        el("span", { class: "conv-from" }, from),
        showTo ? el("span", { class: "conv-arrow", "aria-hidden": "true" }, "→") : null,
        showTo ? el("span", { class: "conv-from" }, it.to) : null,
        el("span", { class: "conv-sep", "aria-hidden": "true" }, "·"),
        el("time", { datetime: it.at, title: new Date(it.at).toLocaleString() }, whenText(it.at))),
      text, more);
  }

  // reportNode: the agent's report, with "Show more" when long
  function reportNode(result) {
    const author = data.assignee || "the agent";
    return el("section", { class: "modal-section" },
      el("h3", {}, `Report from ${author}`),
      collapsible(result, stats, () => reportOpen, (v) => { reportOpen = v; }));
  }

  // rootName: the name of the agent's root (going up through parentId); guard against cycles
  function rootName(agentId) {
    const byId = new Map(project.agents.map((a) => [a.id, a]));
    let a = byId.get(agentId);
    const seen = new Set();
    while (a?.parentId && byId.has(a.parentId) && !seen.has(a.id)) { seen.add(a.id); a = byId.get(a.parentId); }
    return a ? a.name : "The root lead";
  }

  // userDecides: the user can decide the task from the board (also in autonomous mode, where the root decides)
  function userDecides(t) {
    return t.status === "review" && (project.userCanDecide || []).includes(t.id);
  }

  // renderActions: the area is rebuilt only when what must be shown changes
  // (state, the user's decision, stuck, assignee); otherwise the buttons and
  // textarea stay in place on every refresh.
  function renderActions(t, stuck) {
    // mine: the user can decide from the board (also in autonomous mode, where the root decides)
    const mine = userDecides(t);
    // byRoot: in autonomous mode the root of the assignee decides; the user can too
    const byRoot = mine && !(project.userDecides || []).includes(t.id) ? rootName(t.assigneeId) : null;
    // the open questions go into the key: a new report rebuilds the Decide box
    const open = mine ? (data.decisions || []).filter((d) => !d.answeredAt) : [];
    const openKey = JSON.stringify(open.map((d) => [d.id, d.question, d.options, d.multi]));
    // askName: who receives the question from "Ask" (as with comments: the one who left the items, otherwise the assignee)
    const askName = mine ? ((data.todos || []).length && data.todosBy ? data.todosBy : data.assignee) || "" : "";
    // worker: who is working on the task now (Stop stops them; the task then waits for Resume)
    const worker = (project.agents || []).find((a) => a.workingTaskId === t.id);
    const key = [t.status, mine, byRoot, stuck, openKey, askName, worker?.id || 0, !!t.stopped].join("|");
    if (key === actionsKey) return;
    actionsKey = key;

    // run: press an action only once; the buttons are re-enabled if it failed
    const run = (btn, fn) => async () => {
      btn.disabled = true;
      const ok = await fn();
      if (!destroyed) btn.disabled = false;
      return ok;
    };
    const parts = [];
    if (mine) {
      // Decide + the action area (decide.js); the written note is kept when the box is rebuilt
      const hint = (byRoot ? `${byRoot} decides this; you can decide it too.` : "You decide this task.") +
        (askName ? ` A question for ${askName}? Write it and press Ask; Send back starts the work again.` : "");
      dbox = decideBox({
        decisions: open, hint, note: dbox ? dbox.note() : "",
        onSubmit: (action, feedback, answers) => actions.decide(t, action, feedback, answers),
        // a question is not Send back: it goes as a comment only to the assignee
        ask: askName ? { name: askName, onAsk: async (text) => {
          try {
            await api(`/api/tasks/${taskId}/comments`, { method: "POST", body: { text } });
            setTab("conversation");
            load();
            return true;
          } catch (err) { toast(err.message); return false; }
        } } : null,
      });
      decideSlot.replaceChildren(...(dbox.el ? [dbox.el] : []));
      parts.push(dbox.actions);
    } else {
      dbox = null;
      decideSlot.replaceChildren();
    }
    // the comments form sits below the tabs; when the user decides it is hidden (render), and what would have been
    // written there goes into the note in the Decide box, which goes with Accept / Send back
    if (!body.contains(commentForm)) body.append(commentForm);
    if (t.status === "blocked") {
      const accept = el("button", { type: "button", class: "btn small primary" }, "Accept");
      const unblock = el("button", { type: "button", class: "btn small" }, "Unblock");
      accept.addEventListener("click", run(accept, () => actions.taskAction(t, "accept")));
      unblock.addEventListener("click", run(unblock, () => actions.taskAction(t, "unblock")));
      parts.push(el("div", { class: "actions" }, accept, unblock));
    }
    if (t.status === "queued" && t.stopped) {
      const resume = el("button", { type: "button", class: "btn small primary" }, "Resume");
      resume.addEventListener("click", run(resume, () => actions.taskAction(t, "resume")));
      parts.push(el("div", { class: "actions" }, el("span", { class: "hint" }, "You stopped this task; no one picks it up until you resume it."), el("span", { class: "grow" }), resume));
    } else if (worker || t.status === "queued") {
      const stop = el("button", { type: "button", class: "btn small" }, "Stop");
      stop.addEventListener("click", run(stop, () => actions.taskAction(t, "stop")));
      const hint = worker ? `${worker.name} is working on it. Stop ends the run; the task waits until you resume it.` : "Stop keeps it in Queued until you resume it.";
      parts.push(el("div", { class: "actions" }, el("span", { class: "hint" }, hint), el("span", { class: "grow" }), stop));
    }
    if (stuck) {
      const nudge = el("button", { type: "button", class: "btn small" }, "Nudge");
      nudge.addEventListener("click", run(nudge, () => actions.taskAction(t, "nudge")));
      parts.push(el("div", { class: "actions" }, el("span", { class: "hint" }, "No one is moving this task."), nudge));
    }
    // deleted task (opened through Back or a link): only the note and Restore. A sub-task deleted together with
    // the parent is brought back with the whole group (Restore on the group's root).
    if (t.status === "archived") {
      const rootId = t.archivedRoot || t.id;
      const restore = el("button", { type: "button", class: "btn small primary" }, "Restore");
      restore.addEventListener("click", run(restore, async () => {
        try {
          await api(`/api/tasks/${rootId}/restore`, { method: "POST" });
          load();
          return true;
        } catch (err) {
          toast(err.message);
          return false;
        }
      }));
      parts.push(el("div", { class: "actions" },
        el("span", { class: "hint" }, rootId === t.id ? "This task was deleted." : "This task was deleted together with its parent task; Restore brings back the whole group."),
        el("span", { class: "grow" }), restore));
    }
    // Delete: last, discreet (red on hover); the confirmation and Undo are in workspace (actions.deleteTask)
    if (t.status !== "archived") {
      const del = el("button", { type: "button", class: "btn ghost small danger-hover" }, "Delete");
      del.addEventListener("click", run(del, async () => {
        const ok = await actions.deleteTask(t);
        if (ok) onClose();
        return ok;
      }));
      parts.push(el("div", { class: "actions modal-delete" }, el("span", { class: "grow" }), del));
    }
    actionsBox.hidden = !parts.length;
    actionsBox.replaceChildren(...parts); // native replaceChildren does not flatten arrays
  }

  return {
    el: overlay,
    taskId,
    tab: () => tab,
    flowOpen: flow.open,
    // refresh: after a project reload (SSE) we reload the task
    refresh(p) {
      if (destroyed) return;
      if (p) project = p;
      load();
    },
    destroy() {
      if (destroyed) return;
      destroyed = true;
      sideLater = null;
      picker.close(); // also removes the click listener from document
      liveES?.close();
      document.removeEventListener("keydown", onKey);
      document.body.style.overflow = prevOverflow;
      overlay.remove();
    },
  };
}

// duration: 45 s, 23 min, 1 h 05 min
function duration(sec) {
  if (sec < 60) return `${sec} s`;
  const m = Math.round(sec / 60);
  if (m < 60) return `${m} min`;
  return `${Math.floor(m / 60)} h ${String(m % 60).padStart(2, "0")} min`;
}

// compactTokens: 1234567 -> "1.2M"
function compactTokens(n) {
  if (n >= 1e6) return (n / 1e6).toFixed(1).replace(/\.0$/, "") + "M";
  if (n >= 1e3) return Math.round(n / 1e3) + "k";
  return String(n);
}
