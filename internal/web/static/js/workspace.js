import { workRequestBox } from "./project-requests.js";
import { randomAgentName } from "./agent-names.js";
import { api, upload } from "./api.js";
import { openButtons } from "./open-file.js";
import { openImage, closeImage } from "./image-viewer.js";
import { pathLinker } from "./paths.js";
import { mcpRequestBox } from "./mcp-requests.js";
import { el, svg, avatar, toast, clock, kindOf, agentBody, field, projectTopbar, contextChip, effortLabel } from "./ui.js";
import { teamCanvas } from "./canvas.js";
import { agentEditor, editableKey } from "./agent.js";
import { liveRenderer } from "./live.js";
import { stagesEditor } from "./stages.js";
import { moveStage } from "./stage-order.js";
import { recurringPanel } from "./recurring.js";
import { recurringHistory } from "./recurring-history.js";
import { questionBox } from "./questions.js";
import { stuckBox, refreshStuckAges } from "./stuck.js";
import { accessBox } from "./access.js";
import { agentRequestBox } from "./agent-requests.js";
import { taskModal } from "./task-modal.js";
import { statsView } from "./stats.js";
import { memoryView } from "./memory.js";
import { mapView } from "./map.js";
import { brainstormView } from "./brainstorm.js";
import { renderMarkdown, userText, collapsible } from "./md.js";
import { attachMentions, attachSkills } from "./mentions.js";
import { openCodeExplorer, shortcutLabel, modKey } from "./code-explorer.js";
import { libraryProposalBox, librarySharePrompt } from "./library-cards.js";
import { moveAction, moveTask } from "./board-move.js";
import { deletedPanel } from "./deleted.js";
import { taskMatcher } from "./omnibox-logic.js";
import { onPasteFiles, fileThumb, releaseThumb } from "./paste.js";

// long chat messages are shown collapsed: the visible lines (user message / agent code block)
const USER_LINES = 10;
const CODE_LINES = 14;

const SUB_STATUS = {
  queued: "Queued", in_progress: "In progress", review: "Review", blocked: "Blocked", done: "Done",
  archived: "Deleted",
};
const COLUMNS = [
  { title: "Queued", statuses: ["queued"] },
  { title: "In progress", statuses: ["in_progress"] },
  { title: "Review", statuses: ["review", "blocked"] },
  { title: "Done", statuses: ["done"] },
];

const ref = (t) => `T-${t.number}`;

// The Done column initially shows this many cards; "Show N more" brings in all of them.
const DONE_PAGE = 12;

// How many agents are visible next to the board filters; beyond that, the last slot is "+N" with the list of the rest.
const TEAM_SHOWN = 5;

// savedDrawer / saveDrawer: the right panel stays open or closed between pages.
// On narrow screens the panel covers the board, so there we always start with it closed.
function savedDrawer() {
  if (window.innerWidth <= 1100) return false;
  try { return localStorage.getItem("hobstack-drawer") === "1"; } catch { return false; }
}
function saveDrawer(on) {
  try { localStorage.setItem("hobstack-drawer", on ? "1" : "0"); } catch {}
}

// The tabs of the project page; the first is the default.
const TABS = [
  { id: "tasks", label: "Tasks" },
  { id: "team", label: "Team" },
  { id: "files", label: "Files" },
  { id: "memory", label: "Memory" },
  { id: "map", label: "Map" },
  { id: "brainstorm", label: "Brainstorm" },
  { id: "stats", label: "Stats" },
];

// parseWorkspaceRoute: the rest of the hash after #/p/3 -> { tab, agentId, taskId, recurringId, topicId }.
// #/p/3/brainstorm/4 opens topic 4 in Brainstorm.
// The old links #/p/3/agent/7 lead to the Team tab, with agent 7 selected.
// #/p/3/tasks/12 opens the modal of task 12 over the board.
export function parseWorkspaceRoute(rest) {
  const parts = (rest || "").split("/").filter(Boolean);
  // the old addresses (in Romanian) lead to the new tabs
  const legacy = { "task-uri": "tasks", "echipa": "team", "fisiere": "files" };
  if (parts[0] in legacy) parts[0] = legacy[parts[0]];
  if (parts[0] === "agent") {
    return { tab: "team", agentId: /^\d+$/.test(parts[1] || "") ? Number(parts[1]) : null, taskId: null, recurringId: null, topicId: null };
  }
  const tab = TABS.some((t) => t.id === parts[0]) ? parts[0] : TABS[0].id;
  const num = /^\d+$/.test(parts[1] || "") ? Number(parts[1]) : null;
  const agentId = tab === "team" ? num : null;
  const taskId = tab === "tasks" ? num : null;
  // #/p/3/tasks/recurring/5 opens the Run history of recurring task 5 over the board
  const recurringId = tab === "tasks" && parts[1] === "recurring" && /^\d+$/.test(parts[2] || "") ? Number(parts[2]) : null;
  const topicId = tab === "brainstorm" ? num : null;
  const memoryId = tab === "memory" ? num : null; // #/p/3/memory/5 opens entry 5
  const mapKey = tab === "map" && parts[1] ? decodeURIComponent(parts[1]) : null; // #/p/3/map/overview opens that diagram
  return { tab, agentId, taskId, recurringId, topicId, memoryId, mapKey };
}

export async function workspaceView(root, projectId, route) {
  const state = {
    project: await api(`/api/projects/${projectId}`),
    tab: route.tab,
    panel: route.tab === "team" ? "details" : "chat", // the right panel: "details" or "chat"
    selected: null,   // the selected agent (chat and details)
    seen: new Set(),  // the ids of the messages shown in the thread
    delivered: new Set(), // messages already seen as delivered (an old answer no longer marks them "queued")
    agentFilter: null,  // only one agent's tasks; null = all
    liveRunId: null,
    liveStream: null,
    pending: [],      // files picked for the next message
    doneRunId: null,  // the last finished run: activeRunId may stay stale until reload
    // the right panel (chat / details) is open; on Team with an agent in the address it opens by itself
    drawer: route.tab === "team" && !!route.agentId || savedDrawer(),
    doneShown: DONE_PAGE, // how many cards the Done column shows (the rest under "Show N more")
    query: "",            // the board search (title or T-N)
  };
  // the "Open" buttons: created once and moved into the header on every
  // redraw, so the editor selection is not lost
  const info = await api("/api/info").catch(() => ({ editors: [] }));
  const openFolder = el("select", { class: "select-small", "aria-label": "Folder of this project to open" });
  const openFolderLabel = el("span", { class: "menu-label", hidden: true }, "Folder");
  const openBar = buildOpenBar(info.editors || []);
  // the "Open" menu in the top bar: created once, so the open/closed state survives a reload
  const openMenu = el("details", { class: "menu" },
    el("summary", { class: "btn ghost", title: "Open the project folder, an editor or the browser" }, "Open"),
    el("div", { class: "menu-panel" },
      // the code explorer (read-only, inside HobStack); the rest opens outside
      el("button", { type: "button", class: "btn small open-code", title: `Code explorer (${shortcutLabel})`,
        onclick: () => { openMenu.open = false; toggleExplorer(); } },
        "Code explorer", el("kbd", {}, shortcutLabel)),
      openBar));
  const closeMenus = (e) => { if (!openMenu.contains(e.target)) openMenu.open = false; };
  document.addEventListener("pointerdown", closeMenus);
  let disposed = false; // the view was closed: we no longer open streams and no longer draw
  // the view is closed if cleanup was called or if #view was emptied in the meantime
  const gone = () => disposed || !header.isConnected;
  state.selected = state.project.agents.some((a) => a.id === route.agentId) ? route.agentId : firstRootId();
  // the shared field in the top bar (omnibox.js): this project's tasks, and its root lead for "Send to <root>"
  const omniCtx = {
    projectId,
    tasks: () => state.project?.tasks || [],
    root: () => {
      const r = state.project?.agents.find((a) => a.isRoot && !a.detached);
      return r ? { id: r.id, name: r.name } : null;
    },
    onSend: async (agentId, text) => {
      await api(`/api/agents/${agentId}/messages`, { method: "POST", body: { text } });
      // the chat with the lead opens (not toggled closed if it is already open), with the message just sent
      state.panel = "chat";
      setDrawer(true);
      await select(agentId, "chat");
      renderHeader();
    },
    onTask: (id) => { location.hash = `#/p/${projectId}/tasks/${id}`; },
  };
  let editor = null;     // the form in Details
  let editorKey = "";    // editableKey for the data in the form
  let modal = null;      // the open task's modal (address #/p/<id>/tasks/<taskId>)
  let runHistory = null; // the open Run history modal (address #/p/<id>/tasks/recurring/<id>); not "history", it would hide window.history

  const hasFiles = (e) => Array.from(e.dataTransfer?.types || []).includes("Files");
  const dropResets = []; // counter + outline resets, called on any drop/dragend
  // the project title sits in the left column, so the chat starts from
  // the top of the page and fits entirely on screen (including the input field)
  const header = el("div", { class: "ws-head" });
  const tabsNav = el("nav", { class: "top-tabs", "aria-label": "Project sections" });
  // the agents' open questions ("Needs you"): the container is created once
  // and is not removed from the page, so a typed answer is not lost
  // Two sub-containers created once: the questions and the blocked tasks are
  // redrawn separately, so a change in the blocked list does not erase
  // the answer typed to a question.
  const needsTitle = el("h2", { class: "col-head needs-head" });
  const questionsBox = el("div", { class: "needs-questions" });
  const stuckList = el("div", { class: "needs-stuck" });
  const fillList = el("div", { class: "needs-fill" });
  const accessList = el("div", { class: "needs-access" });
  const agentReqList = el("div", { class: "needs-agent-requests" });
  const mcpReqList = el("div", { class: "needs-mcp-requests" });
  let mcpReqKey = null;
  const workReqList = el("div", { class: "needs-work-requests" });
  const libraryList = el("div", { class: "needs-library" });
  const accountList = el("div", { class: "needs-account" });
  const needsBox = el("section", { class: "needs-you", "aria-live": "polite", hidden: true },
    needsTitle, accountList, questionsBox, fillList, stuckList, accessList, agentReqList, mcpReqList, workReqList, libraryList);
  // the ages of the blocked tasks ("N min") update every minute,
  // without redrawing the boxes
  const agesTimer = setInterval(() => refreshStuckAges(needsBox), 60000);
  let questionsKey = null; // the ids of the questions last drawn in the strip
  let fillKey = null;      // the "To fill in" tasks last drawn
  let stuckKey = null;     // the ids of the blocked tasks last drawn
  let agentReqKey = null;  // the ids of the agent requests last drawn
  let libraryKey = null;   // the ids of the Library proposals last drawn
  let workReqKey = null;   // the ids of the work requests last drawn
  let accountKey = null;   // the account error last drawn
  let accessKey = null;    // id:count of the access requests last drawn
  const canvas = teamCanvas({
    // click on an agent: the drawer opens with its chat (double click = details)
    onSelect: (id) => { setDrawer(true); select(id, "chat"); },
    onEdit: (id) => select(id, "details"),
    onChanged: () => reload(),
    onCreate: (pos, link) => createAgent(pos, link),
    onDelete: (id) => deleteAgent(id),
    onAdd: () => { location.hash = `#/p/${projectId}/agents/new` + (state.selected ? `?parent=${state.selected}` : ""); },
  });
  // in the head of the right panel you pick who you talk to (tabs with the agents)
  const strip = el("div", { class: "team-strip", role: "group", "aria-label": "Team" });
  const board = el("div", { class: "board" });
  const count = el("span", { class: "board-count" });
  const boardTools = el("div", { class: "actions" }); // Recurring, Columns
  const pausedNote = el("span", { class: "paused-note", hidden: true });
  const editorSlot = el("div"); // the columns editor, opened on request
  const folderChips = el("div", { class: "folder-chips", role: "group", "aria-label": "Filter tasks" });
  // search by title (or number: T-215 / 215); the field stays the same between redraws, so it does not lose focus
  const taskSearch = el("input", { type: "search", class: "task-search", placeholder: "Search tasks", "aria-label": "Search tasks by title" });
  taskSearch.addEventListener("input", () => { state.query = taskSearch.value; renderBoard(); });
  taskSearch.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && taskSearch.value) { e.stopPropagation(); taskSearch.value = ""; state.query = ""; renderBoard(); }
  });
  // the team's avatars, next to the filters: click = chat with the agent; beyond TEAM_SHOWN agents, the last is "+N" with the rest in the list
  const teamBox = el("div", { class: "board-team", role: "group", "aria-label": "Team" });
  const teamActions = el("span", { class: "team-actions" }); // Start / Stop team, next to the team on row 1
  let teamKey = null; // what was drawn last time (the list stays open between refreshes)
  let teamOutside = null; // the "click outside" listener of the open "+N" list
  const subsOpen = new Set(); // the groups expanded on the board (root id); they stay on refresh
  let boardPanel = null; // "stages" | "task" | "recurring" | "deleted" | null
  let dragging = null; // the task being dragged on the board now (null = none)
  let explorer = null; // the open code explorer (Cmd/Ctrl+P), null = closed
  let stageDrag = null; // the id of the own column whose header is being dragged (null = none)
  let dragFrom = null, dragOver = null; // the column the card left from and the one it is over now
  let cardMenu = null; // the open "⋯" menu ({ btn, close }); only one at a time
  let boardStale = false; // a refresh that arrived while dragging / while the menu is open: drawn afterwards
  let recurring = null; // the Recurring panel when open ({ el, update, edit })
  const boardHint = el("p", { class: "hint board-hint" }, "Every project is different: set up your own columns (work stages) with the Columns button.");
  const filesList = el("div", { class: "files-list" });
  const projectPicker = el("input", { type: "file", multiple: true, hidden: true });
  projectPicker.addEventListener("change", () => { uploadProjectFiles(projectPicker.files); projectPicker.value = ""; });
  const filesSection = el("section", { class: "section" },
    el("div", { class: "section-head" },
      el("h2", {}, "Files"),
      el("button", { type: "button", class: "btn small", onclick: () => projectPicker.click() }, "Upload"),
      projectPicker),
    filesList);
  setupDrop(filesSection, uploadProjectFiles);
  const consoleHead = el("div", { class: "console-head" });
  const thread = el("div", { class: "thread", "aria-live": "polite" });
  // stickBottom: the user is at the end of the chat (under 120px); if they scrolled up to read, new messages no longer bring them down
  let stickBottom = true;
  thread.addEventListener("scroll", () => {
    stickBottom = thread.scrollHeight - thread.scrollTop - thread.clientHeight < 120;
  });
  const input = el("textarea", { rows: 1, "aria-label": "Message" });
  const note = el("span", { class: "hint" });
  const chips = el("div", { class: "chips" });
  const chatPicker = el("input", { type: "file", multiple: true, hidden: true });
  chatPicker.addEventListener("change", () => { addPending(chatPicker.files); chatPicker.value = ""; });
  const clip = el("button", {
    type: "button", class: "clip", "aria-label": "Attach files", title: "Attach files",
    onclick: () => chatPicker.click(),
  }, "\u{1F4CE}");
  let sending = false; // sending in progress: blocks a double submit
  const sendBtn = el("button", { type: "submit", class: "btn primary" }, "Send");
  const composer = el("form", { onsubmit: send }, clip, chatPicker, input, sendBtn);
  onPasteFiles(input, addPending);
  // the field grows with the text (up to max-height from the CSS, then scroll); after sending it returns to one row
  const grow = () => {
    input.style.height = "auto";
    input.style.height = input.scrollHeight + "px";
  };
  input.addEventListener("input", grow);
  input.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      composer.requestSubmit();
    }
  });

  // the right panel: on Team it has two tabs (Details | Chat), otherwise only chat
  const panelTabs = el("div", { class: "panel-tabs", role: "tablist" });
  const detailsBox = el("div", { class: "details" });
  // the selected agent's open question, above the input field
  const chatQuestion = el("div", { class: "chat-question", hidden: true });
  const chatShare = el("div", { class: "chat-share", hidden: true }); // the selected agent's Library proposals
  let chatShareKey = null;
  let chatQuestionKey = null; // the id of the question last drawn in the chat
  const threadHint = el("div", { class: "thread-hint" });
  // paths in the chat become links (code files: the explorer at the line, the rest Show in Finder); the server's answers are remembered per chat
  const paths = pathLinker(projectId, () => state.selected, (ref) => toggleExplorer(ref));
  const quick = el("div", { class: "quick-actions" }); // Ask for status, Give a task, Open T-<nr>
  const chatBox = el("div", { class: "chat" }, threadHint, thread, chatShare, chatQuestion, el("div", { class: "composer" }, chips, composer, quick, note));
  // @ in a message: the project's code files (paths relative to the selected agent's folder)
  attachMentions(input, chatBox.querySelector(".composer"), async (q) => {
    const agent = state.selected ? `&agent=${state.selected}` : "";
    const res = await api(`/api/projects/${projectId}/code-files?q=${encodeURIComponent(q)}${agent}`);
    return res.files;
  });
  // "/" at the start of the message: the skills enabled in the project (kept 30 s, so the list appears immediately)
  let skillsCache = null;
  attachSkills(input, chatBox.querySelector(".composer"), async () => {
    if (!skillsCache || Date.now() - skillsCache.at > 30000) {
      skillsCache = { at: Date.now(), list: await api(`/api/projects/${projectId}/skills`) };
    }
    return skillsCache.list;
  });
  const drawerClose = el("button", {
    type: "button", class: "drawer-close", "aria-label": "Close panel", title: "Close",
    onclick: () => setDrawer(false),
  }, "×");
  const consoleBox = el("aside", { class: "console", "aria-label": "Agent panel" },
    el("div", { class: "drawer-top" }, strip, drawerClose),
    consoleHead, panelTabs, detailsBox, chatBox);
  setupDrop(chatBox, addPending);

  // the Stats tab: the data loads only on entering the tab (no auto-refresh)
  const stats = statsView(projectId, {
    agentKind: (id) => kindOf(state.project.agents.find((a) => a.id === id)),
    agentRole: (id) => state.project.agents.find((a) => a.id === id)?.role || "",
  });
  // the Brainstorm tab: the topic list loads from the start (badge with the open questions)
  let bsBadge = 0;
  const brainstorm = brainstormView(projectId, {
    agents: () => state.project.agents,
    onBadge: (n) => { if (n !== bsBadge) { bsBadge = n; renderTabs(); } },
  });
  // the Memory tab: loads on first entry, then on "memory" events
  const memory = memoryView(projectId);
  // the Map tab: the project map's diagrams; a node with a file opens the code explorer (toggleExplorer is hoisted)
  const map = mapView(projectId, { onCode: (start) => toggleExplorer(start) });
  const bodies = {
    "team": el("div", { class: "tab-body team-body" }, canvas.el),
    "tasks": el("section", { class: "tab-body tasks-body" },
      el("div", { class: "board-toolbar" }, taskSearch, folderChips, pausedNote, el("span", { class: "grow" }), boardTools, count),
      editorSlot,
      el("div", { class: "board-row" }, needsBox, board),
      boardHint),
    "files": el("div", { class: "tab-body files-body" }, filesSection),
    "memory": memory.el,
    "map": map.el,
    "brainstorm": brainstorm.el,
    "stats": stats.el,
  };
  const ws = el("div", { class: "ws" },
    header,
    el("div", { class: "ws-body" },
      el("div", { class: "ws-main" }, Object.values(bodies)),
      consoleBox));
  root.append(ws);

  // setDrawer: opens / closes the right panel (chat and details)
  function setDrawer(on) {
    state.drawer = on;
    saveDrawer(on);
    applyDrawer();
    if (on && !chatBox.hidden) scrollDown(true);
  }
  function applyDrawer() {
    ws.classList.toggle("drawer-open", state.drawer);
    consoleBox.hidden = !state.drawer;
  }
  // openAgent: the agent in the panel, on Chat or Details (top bar, avatars)
  async function openAgent(id, panel) {
    if (state.drawer && id === state.selected && state.panel === panel) { setDrawer(false); return; }
    state.panel = panel;
    setDrawer(true);
    await select(id, panel);
    renderHeader();
  }

  // toggleExplorer: opens / closes the code explorer (Cmd/Ctrl+P, the Code button);
  // start = { project?, folder, path, line, to } opens the file directly (click on a path in the chat);
  // project = a linked project: that project's explorer, with the agents from here for Ask
  let explorerPid = projectId;
  async function toggleExplorer(start) {
    const pid = start?.project || projectId;
    if (explorer && (!start || explorerPid === pid)) { if (start) explorer.goTo(start); else explorer.close(); return; }
    explorer?.close();
    let project = state.project;
    if (pid !== projectId) {
      try { project = { ...(await api(`/api/projects/${pid}`)), agents: state.project.agents }; }
      catch (err) { toast(err.message); return; }
      if (explorer) return; // opened in the meantime
    }
    const rootId = state.project.agents.find((a) => a.isRoot && !a.detached)?.id ?? firstRootId();
    explorerPid = pid;
    explorer = openCodeExplorer({
      projectId: pid, project,
      // the agent in the panel, if it can receive messages (an unlinked agent does not work): otherwise the root
      defaultAgentId: state.drawer && state.project.agents.some((a) => a.id === state.selected && !a.detached) ? state.selected : rootId,
      onAsk: prefillChat,
      onClose: () => { explorer = null; },
      start,
    });
  }

  // prefillChat: the open agent's chat, with text at the start of the field (the typed text stays after it)
  async function prefillChat(agentId, text) {
    if (!(state.drawer && state.selected === agentId && state.panel === "chat")) await openAgent(agentId, "chat");
    input.value = text + input.value.replace(/^\s+/, "");
    input.setSelectionRange(text.length, text.length);
    input.dispatchEvent(new Event("input", { bubbles: true })); // the field's height, the draft
    input.focus();
  }

  // Cmd/Ctrl+P on the project pages: the code explorer instead of the print dialog
  const onShortcut = (e) => {
    if (modKey(e) && !e.shiftKey && !e.altKey && e.key.toLowerCase() === "p") {
      e.preventDefault();
      toggleExplorer();
    }
  };
  document.addEventListener("keydown", onShortcut);

  // ---------- drawing ----------
  function renderAll() {
    renderHeader();
    applyDrawer();
    renderTabs();
    renderTeam();
    renderStrip();
    renderBoard();
    renderConsoleHead();
    renderChatQuestion();
    renderChatShare();
    renderNeeds();
    renderDetails();
  }

  // ---------- questions for the user ----------
  // openQuestionOf: the agent's first open question (they are in order of arrival)
  function openQuestionOf(agentId) {
    return (state.project.questions || []).find((q) => q.agentId === agentId) || null;
  }

  // questionNode: the box of a question, with the agent's name and the task (T-<nr>) if it has one
  function questionNode(q) {
    const p = state.project;
    const agent = p.agents.find((a) => a.id === q.agentId);
    const task = q.taskId ? p.tasks.find((t) => t.id === q.taskId) : null;
    return questionBox(q, {
      agentName: agent ? agent.name : "Agent",
      avatar: agent ? avatar(agent.name, kindOf(agent), 20) : null,
      taskRef: task ? ref(task) : null,
      onDone: reload,
    });
  }

  // stuckNode: the box of a blocked task (nobody is moving it)
  function stuckNode(s) {
    return stuckBox(s, {
      agent: state.project.agents.find((a) => a.id === s.agentId),
      projectId,
      onDone: reload,
      onOpen: openDetails,
    });
  }

  // agentReqNode: the box of an add_agent request (a lead wants a new agent)
  function agentReqNode(r) {
    return agentRequestBox(r, {
      lead: state.project.agents.find((a) => a.id === r.leadId),
      onDone: reload,
    });
  }

  // accountNode: the project's Claude account failed authentication; the project is paused
  function accountNode(p) {
    return el("div", { class: "question access" },
      el("div", { class: "question-head" },
        el("span", { class: "label" }, "CLAUDE ACCOUNT"),
        el("strong", {}, `Claude account ${p.accountName} failed`)),
      el("p", { class: "question-text" }, el("code", {}, p.accountError)),
      el("p", { class: "question-text hint" }, p.paused
        ? "The project is paused. Replace the token or check the account in Settings, then Start team."
        : "Agents can't run on this account until you replace the token or check it again in Settings."),
      el("div", { class: "actions" }, el("a", { class: "btn small primary", href: "#/settings/accounts" }, "Open Settings")));
  }

  // accessNode: the box of an access request (a tool denied to an agent)
  function accessNode(r) {
    return accessBox(r, {
      agent: state.project.agents.find((a) => a.id === r.agentId),
      projectId,
      onDone: reload,
      onOpen: openDetails,
    });
  }

  // openDetails: "Open <agent>" from Needs you stays on the current page and opens the agent's panel on Details
  // (Cmd/Ctrl/Shift/middle click go to the link, in a new tab)
  function openDetails(href, e) {
    if (e && (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0)) return;
    const id = Number(href.split("/").pop());
    if (!state.project.agents.some((a) => a.id === id)) return; // agent gone: the link leads to Team
    e?.preventDefault();
    state.panel = "details";
    setDrawer(true);
    select(id, "details").then(renderHeader);
  }

  // fillNode: "To fill in" card: a finished task that still has items left for the user
  function fillNode(f) {
    const agent = state.project.agents.find((a) => a.id === f.agentId);
    return el("div", { class: "question fill-in" },
      el("div", { class: "question-head" }, el("strong", {}, `To fill in \u00b7 ${f.open}`)),
      el("p", { class: "question-text fill-title" }, f.title),
      f.first ? el("p", { class: "question-text hint" }, f.first) : null,
      el("div", { class: "actions" },
        el("span", { class: "task-id" }, `T-${f.number}`), agent ? el("span", { class: "hint" }, agent.name) : null,
        el("span", { class: "grow" }),
        el("a", { class: "btn small primary", href: `#/p/${projectId}/tasks/${f.taskId}` }, "Fill in")));
  }

  // fillAllBar: "N to fill in · Mark all done" above the "To fill in" cards (ticks everything at once)
  function fillAllBar(fills) {
    const items = fills.reduce((n, f) => n + f.open, 0);
    const btn = el("button", { class: "btn small", type: "button" }, "Mark all done");
    btn.onclick = async () => {
      if (!confirm(`Mark all ${items} open item${items === 1 ? "" : "s"} on ${fills.length} tasks as done?`)) return;
      btn.disabled = true;
      try {
        const r = await api(`/api/projects/${projectId}/fill-ins/done`, { method: "POST" });
        toast(`Marked ${r.ticked} item${r.ticked === 1 ? "" : "s"} as done`, "ok");
        reload();
      } catch (e) { toast(e.message, "error"); btn.disabled = false; }
    };
    return el("div", { class: "fill-all" },
      el("span", { class: "hint" }, `${fills.length} tasks to fill in`), el("span", { class: "grow" }), btn);
  }

  // renderNeeds: the "Needs you" strip. The title and visibility are updated
  // always; the questions and blocked tasks are each redrawn only when
  // their set changes: frequent reloads (SSE) would erase the answer you are typing.
  function renderNeeds() {
    const questions = state.project.questions || [];
    const stuck = state.project.stuck || [];
    const access = state.project.access || [];
    const agentReqs = state.project.agentRequests || [];
    const workReqs = state.project.workRequests || [];
    const fills = state.project.fillIns || [];
    const proposals = state.project.libraryProposals || [];
    const mcpReqs = state.project.mcpRequests || [];
    const total = mcpReqs.length + proposals.length + questions.length + fills.length + stuck.length + access.length + agentReqs.length + workReqs.length + (state.project.accountError ? 1 : 0);
    needsTitle.replaceChildren(el("span", {}, "Needs you"), el("span", { class: "col-count" }, total));
    needsBox.hidden = !total;
    const qKey = questions.map((q) => q.id).join(",");
    if (qKey !== questionsKey) {
      questionsKey = qKey;
      questionsBox.replaceChildren(...questions.map(questionNode)); // native replaceChildren does not flatten arrays
    }
    const fKey = fills.map((f) => f.taskId + ":" + f.open).join(",");
    if (fKey !== fillKey) {
      fillKey = fKey;
      fillList.replaceChildren(fills.length > 1 ? fillAllBar(fills) : "", ...fills.map(fillNode));
    }
    const sKey = stuck.map((s) => s.taskId).join(",");
    if (sKey !== stuckKey) {
      stuckKey = sKey;
      stuckList.replaceChildren(...stuck.map(stuckNode));
    }
    const aKey = access.map((r) => `${r.id}:${r.count}`).join(",");
    if (aKey !== accessKey) {
      accessKey = aKey;
      accessList.replaceChildren(...access.map(accessNode));
    }
    const rKey = agentReqs.map((r) => r.id).join(",");
    if (rKey !== agentReqKey) {
      agentReqKey = rKey;
      agentReqList.replaceChildren(...agentReqs.map(agentReqNode));
    }
    const mKey = mcpReqs.map((r) => r.id).join(",");
    if (mKey !== mcpReqKey) {
      mcpReqKey = mKey;
      mcpReqList.replaceChildren(...mcpReqs.map((r) => mcpRequestBox(r, { agent: state.project.agents.find((a) => a.id === r.agentId), onDone: reload })));
    }
    const wKey = workReqs.map((r) => r.id).join(",");
    if (wKey !== workReqKey) {
      workReqKey = wKey;
      workReqList.replaceChildren(...workReqs.map((r) => workRequestBox(r, { onDone: reload })));
    }
    const lKey = proposals.map((p) => p.id).join(",");
    if (lKey !== libraryKey) {
      libraryKey = lKey;
      libraryList.replaceChildren(...proposals.map((p) => libraryProposalBox(p, { onDone: reload })));
    }
    const acKey = state.project.accountError ? `${state.project.accountName}:${state.project.accountError}` : "";
    if (acKey !== accountKey) {
      accountKey = acKey;
      accountList.replaceChildren(...(acKey ? [accountNode(state.project)] : []));
    }
  }

  // renderChatQuestion: the selected agent's question in the chat; same rule:
  // we redraw only when the question changes
  function renderChatQuestion() {
    const q = state.selected ? openQuestionOf(state.selected) : null;
    const key = q ? String(q.id) : "";
    if (key === chatQuestionKey) return;
    chatQuestionKey = key;
    chatQuestion.hidden = !q;
    chatQuestion.replaceChildren(...(q ? [questionNode(q)] : []));
  }

  // renderChatShare: the selected agent's open Library proposals (the "Share to ... library?" card);
  // redrawn only when the set changes (the agent or the proposals)
  function renderChatShare() {
    const mine = state.selected ? (state.project.libraryProposals || []).filter((p) => p.madeByAgentId === state.selected) : [];
    const key = state.selected + ":" + mine.map((p) => p.id).join(",");
    if (key === chatShareKey) return;
    chatShareKey = key;
    chatShare.hidden = !mine.length;
    chatShare.replaceChildren(...mine.map((p) => librarySharePrompt(p, { onDone: reload })));
    if (mine.length) scrollDown();
  }

  // renderTabs: the active tab of the page and of the right panel
  function renderTabs() {
    ws.dataset.tab = state.tab;
    tabsNav.replaceChildren(
      ...TABS.map((t) => el("a", {
      class: "tab", href: `#/p/${projectId}/${t.id}`,
      "aria-current": t.id === state.tab ? "page" : null,
    }, t.label, t.id === "brainstorm" && bsBadge
      ? el("span", { class: "tab-badge", title: `${bsBadge} open ${bsBadge === 1 ? "question" : "questions"}` }, bsBadge) : null)));
    for (const [id, body] of Object.entries(bodies)) body.hidden = id !== state.tab;
    const panel = state.panel;
    panelTabs.replaceChildren(...[["details", "Details"], ["chat", "Chat"]].map(([id, label]) =>
      el("button", {
        type: "button", role: "tab", class: "panel-tab", "aria-selected": String(panel === id),
        onclick: () => { state.panel = id; renderTabs(); if (id === "chat") scrollDown(true); },
      }, label)));
    consoleBox.classList.toggle("on-details", panel === "details"); // the thread hint is only for chat
    detailsBox.hidden = panel !== "details";
    chatBox.hidden = panel !== "chat";
  }

  function renderStrip() {
    strip.replaceChildren(...state.project.agents.map((a) => el("button", {
      type: "button", class: "strip-agent" + (a.id === state.selected ? " selected" : ""),
      "aria-pressed": String(a.id === state.selected), title: a.role || a.name,
      onclick: () => select(a.id),
    },
      avatar(a.name, kindOf(a), 20),
      el("span", {}, a.name),
      openQuestionOf(a.id) ? el("span", { class: "ask-mark", title: "Waiting for your answer" }, "?") : null,
      (a.status || "").toLowerCase() === "working" ? el("span", { class: "dot working", title: "Working" }) : null)));
    strip.querySelector(".selected")?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }

  // renderDetails: the selected agent's form. We do not rebuild a form
  // modified by the user; an unmodified one is rebuilt if the data changed.
  function renderDetails(force) {
    const a = selectedAgent();
    if (!a) {
      editor?.destroy();
      editor = null;
      editorKey = "";
      detailsBox.replaceChildren(el("p", { class: "empty" }, "Pick an agent on the canvas, or double-click empty space to create one."));
      return null;
    }
    const key = a.id + ":" + editableKey(a, state.project.agents);
    if (!force && editor && editorKey.startsWith(a.id + ":") && (editor.isDirty() || key === editorKey)) return editor;
    editor?.destroy();
    editorKey = key;
    editor = agentEditor({
      projectId, project: state.project, info, agent: a,
      onSaved: () => reload(),
      onDeleted: async () => { state.selected = null; editor = null; await reload(); },
    });
    detailsBox.replaceChildren(editor.el);
    return editor;
  }

  // leaveEditor: true if we can switch the agent in the form (without unsaved
  // changes or the user confirmed giving them up)
  function leaveEditor() {
    if (!editor || !editor.isDirty()) return true;
    if (!confirm("You have unsaved changes to " + (selectedAgent()?.name || "agent") + ". Discard them?")) return false;
    editor.destroy();
    editor = null;
    return true;
  }

  // createAgent: new agent put on the canvas at pos. link = {parentId, detached}:
  // in an agent's team, linked to the user or unlinked.
  async function createAgent(pos, { parentId, detached }) {
    if (!leaveEditor()) return;
    const name = randomAgentName(state.project.agents.map((a) => a.name)); // a free funny name
    const body = agentBody({
      name, role: "", model: "sonnet", background: "", instructions: "", doneDef: "",
      tools: ["write", "shell"], responsibilities: "", parentId, reviewerId: null, detached,
      folderId: state.project.agents.find((x) => x.id === parentId)?.folderId ?? null, // like its boss
    });
    try {
      const a = await api(`/api/projects/${projectId}/agents`, { method: "POST", body });
      if (pos) await api(`/api/agents/${a.id}/position`, { method: "PUT", body: pos });
      state.selected = a.id;
      state.panel = "details";
      await reload();
      if (gone()) return;
      renderDetails(true)?.focusName();
      syncHash();
      await loadThread();
    } catch (err) {
      toast(err.message);
    }
  }

  // deleteAgent: the x button on the node
  async function deleteAgent(id) {
    const a = state.project.agents.find((x) => x.id === id);
    if (!a || !confirm(`Delete agent ${a.name}? Its finished tasks stay on the board, without an assignee.`)) return;
    try {
      await api(`/api/agents/${id}`, { method: "DELETE" });
    } catch (err) {
      toast(err.message);
      return;
    }
    if (state.selected === id) {
      editor?.destroy();
      editor = null;
      state.selected = null;
    }
    await reload();
    await loadThread();
  }

  // syncHash: on Team, the address contains the selected agent (refresh keeps it).
  // replaceState does not trigger hashchange, so it does not go through the router.
  function syncHash() {
    if (state.tab !== "team" || !state.selected) return;
    const want = `#/p/${projectId}/team/${state.selected}`;
    if (location.hash !== want) history.replaceState(null, "", want);
  }

  // update: the route changed within the same project (another tab or another agent)
  async function update(r) {
    syncModal(r.taskId);
    syncHistory(r.recurringId);
    if (r.tab === "team" && state.tab !== "team") state.panel = "details"; // entering Team shows Details
    if (r.tab !== "team" && state.tab === "team") state.panel = "chat"; // leaving Team: back to chat
    const enteringStats = r.tab === "stats" && state.tab !== "stats";
    state.tab = r.tab;
    renderNeeds(); // the "N need you" label in the top bar appears only outside the board
    if (r.tab === "team" && r.agentId && r.agentId !== state.selected) {
      if (!state.project.agents.some((a) => a.id === r.agentId)) { renderTabs(); return; }
      state.panel = "details";
      state.drawer = true;
      applyDrawer();
      await select(r.agentId);
      return;
    }
    renderTabs();
    if (enteringStats) stats.load();
    if (r.tab === "memory") memory.enter(r.memoryId); else memory.destroy(); // the modal does not stay over another tab
    if (r.tab === "map") map.enter(r.mapKey); else map.destroy();
    if (r.tab === "brainstorm") brainstorm.open(r.topicId);
    syncHash();
    if (!chatBox.hidden) scrollDown(true);
  }

  // renderHeader: the top bar is built once (projectTopbar), so the shared field keeps its text and focus across
  // reloads; here only the parts that change are refreshed: the folders in Open, Start / Stop team, the team.
  function renderHeader() {
    const p = state.project;
    const folders = p.folders || [];
    const keep = openFolder.value;
    // this project's folders (not other projects): the name and where it is, so similar names are not confused
    openFolder.replaceChildren(...folders.map((f) => el("option", { value: f.id, title: f.path }, `${f.name} \u2014 ${homePath(f.path)}`)));
    if (folders.some((f) => String(f.id) === keep)) openFolder.value = keep;
    openFolder.hidden = folders.length < 2;
    openFolderLabel.hidden = openFolder.hidden;
    teamActions.replaceChildren(p.paused
      ? el("button", { type: "button", class: "btn", title: "The team is paused: agents answer your messages but don't pick up tasks until you start it.",
        onclick: () => projectAction("resume") }, "Start team")
      : el("button", { type: "button", class: "btn", onclick: () => projectAction("stop") }, "Stop team"));
    renderTeamFaces(p.agents);
    if (!header.firstChild) {
      header.append(projectTopbar({
        sections: tabsNav,
        team: teamBox,
        teamActions,
        omni: () => (gone() ? null : omniCtx),
        right: [openMenu,
          el("a", { class: "btn ghost", href: `#/p/${projectId}/edit`, title: "Goal, shared context, folders, linked projects" }, "Instructions"),
          el("button", { type: "button", class: "btn primary", onclick: newTaskFromTop }, "+ Task")],
      }));
    }
  }

  // renderTeamFaces: the team on the top bar's first row. The root lead comes first, as a chip with the team's state
  // (idle / working / paused); then the avatars. Up to TEAM_SHOWN all are visible; beyond that, the first TEAM_SHOWN-1
  // and "+N", which opens the list with the rest. Redrawn only when the team changes.
  function renderTeamFaces(list) {
    const working = (a) => (a.status || "").toLowerCase() === "working";
    const rootId = firstRootId();
    const agents = [...list].sort((a, b) => (b.id === rootId) - (a.id === rootId));
    const paused = !!state.project.paused;
    const key = JSON.stringify([paused, agents.map((a) => [a.id, a.name, kindOf(a), working(a)])]);
    if (key === teamKey) return;
    teamKey = key;
    const shown = agents.length > TEAM_SHOWN ? agents.slice(0, TEAM_SHOWN - 1) : agents;
    const rest = agents.slice(shown.length);
    const face = (a) => {
      if (a.id !== rootId) {
        return el("button", {
          type: "button", class: "team-face" + (working(a) ? " working" : ""), title: `${a.name}${working(a) ? " (working)" : ""}: chat`,
          "aria-label": `Chat with ${a.name}`, onclick: () => openAgent(a.id, "chat"),
        }, avatar(a.name, kindOf(a), 28));
      }
      const label = paused ? "paused" : working(a) ? "working" : "idle";
      return el("button", {
        type: "button", class: `team-root s-${label}`, title: `${a.name} (${label}): chat`,
        "aria-label": `Chat with ${a.name}`, onclick: () => openAgent(a.id, "chat"),
      }, avatar(a.name, kindOf(a), 26), el("span", { class: "team-state" }, label),
        // a chat bubble + "Chat": a click on the chip opens the chat with the root lead
        el("span", { class: "team-chat" },
          svg("svg", { viewBox: "0 0 16 16", width: 14, height: 14, "aria-hidden": "true" },
            svg("path", { d: "M3 3.5h10a1 1 0 0 1 1 1v6a1 1 0 0 1-1 1H7l-3 2.5v-2.5H3a1 1 0 0 1-1-1v-6a1 1 0 0 1 1-1z",
              fill: "none", stroke: "currentColor", "stroke-width": "1.4", "stroke-linejoin": "round" })),
          "Chat"));
    };
    const wasOpen = !!teamBox.querySelector(".team-more[open]");
    if (teamOutside) { document.removeEventListener("click", teamOutside); teamOutside = null; }
    let more = null;
    if (rest.length) {
      more = el("details", { class: "menu team-more" },
        el("summary", { class: "avatar more", style: "--size:30px", title: `${rest.length} more`, "aria-label": `${rest.length} more agents` }, `+${rest.length}`),
        el("div", { class: "menu-panel filter-panel" },
          el("span", { class: "menu-label" }, "Team"),
          rest.map((a) => el("button", {
            type: "button", class: "filter-item", title: `Chat with ${a.name}`,
            onclick: () => { more.open = false; openAgent(a.id, "chat"); },
          }, avatar(a.name, kindOf(a), 22), el("span", { class: "grow" }, a.name),
            working(a) ? el("span", { class: "dot working", title: "Working" }) : null))));
    }
    if (more) {
      // click outside closes the list; the listener exists only while it is open
      const outside = (e) => { if (!more.contains(e.target)) more.open = false; };
      more.addEventListener("toggle", () => {
        if (more.open) { document.addEventListener("click", outside); teamOutside = outside; }
        else { document.removeEventListener("click", outside); if (teamOutside === outside) teamOutside = null; }
      });
    }
    teamBox.replaceChildren(...shown.map(face), ...(more ? [more] : []));
    if (more && wasOpen) more.open = true; // redrawn while it was open (e.g. an agent started working)
    teamBox.hidden = !agents.length;
  }

  // newTaskFromTop: "+ Task" from the top bar (or "+ Add a task" from a column): the board with the form
  // open; stageId (from a stage's column) preselects the stage at Assignee
  function newTaskFromTop(stageId = null) {
    if (typeof stageId !== "number") stageId = null; // the event comes from onclick
    if (state.tab !== "tasks") {
      window.addEventListener("hashchange", () => { if (boardPanel !== "task") toggleTaskForm(stageId); }, { once: true });
      location.hash = `#/p/${projectId}/tasks`;
      return;
    }
    if (boardPanel !== "task") return toggleTaskForm(stageId);
    const who = editorSlot.querySelector(".task-form select");
    if (who && stageId) { who.value = "stage:" + stageId; who.dispatchEvent(new Event("change")); }
    editorSlot.querySelector("input")?.focus();
  }

  function buildOpenBar(editors) {
    let saved = null;
    try { saved = localStorage.getItem("hobstack-editor"); } catch {}
    const known = editors.some((e) => e.id === saved);
    const select = el("select", {
      class: "select-small", "aria-label": "Editor",
      value: known ? saved : editors[0]?.id,
      onchange: () => { try { localStorage.setItem("hobstack-editor", select.value); } catch {} },
    }, editors.map((e) => el("option", { value: e.id }, e.name)));
    return el("div", { class: "open-bar" },
      openFolderLabel,
      openFolder,
      el("span", { class: "menu-label" }, "Open in"),
      el("button", { type: "button", class: "btn small", onclick: () => openIn("folder") }, "Folder"),
      el("button", { type: "button", class: "btn small", onclick: () => openIn("browser") }, "Browser"),
      editors.length > 0 && [select,
        el("button", { type: "button", class: "btn small", onclick: () => openIn("editor", select.value) }, "Editor")]);
  }

  async function openIn(target, editor) {
    openMenu.open = false;
    try {
      await api(`/api/projects/${projectId}/open`, { method: "POST", body: { target, editor, folderId: openFolder.hidden ? null : Number(openFolder.value) } });
    } catch (err) {
      toast(err.message);
    }
  }

  function renderTeam() {
    canvas.render(state.project, state.selected);
  }

  // renderBoard: the standard columns, with the project's stages (own columns) between In progress and Review
  function renderBoard() {
    // while you drag a card or its menu is open, the board is not redrawn (the card would vanish from under the mouse)
    if (dragging || stageDrag || cardMenu) { boardStale = true; return; }
    boardStale = false;
    const p = state.project;
    const byId = new Map(p.agents.map((a) => [a.id, a]));
    const stages = p.stages || [];
    if (!p.agents.some((a) => a.id === state.agentFilter)) state.agentFilter = null;
    // Filter: the chosen agent; the menu is a new <details> on every draw, so it closes by itself
    const who = p.agents.find((a) => a.id === state.agentFilter);
    const filter = el("details", { class: "menu board-filter" },
      el("summary", { class: "seg" + (who ? " active" : "") }, who ? `Assignee: ${who.name}` : "Filter"),
      el("div", { class: "menu-panel filter-panel" },
        el("span", { class: "menu-label" }, "Assignee"),
        [null, ...p.agents].map((a) => el("button", {
          type: "button", class: "filter-item" + ((a?.id ?? null) === state.agentFilter ? " on" : ""),
          onclick: () => { state.agentFilter = a ? a.id : null; renderBoard(); },
        }, a ? [avatar(a.name, kindOf(a), 20), a.name] : "Everyone"))));
    folderChips.replaceChildren(filter); // only Filter (the agent): All tasks / Mine / the folders were removed
    pausedNote.hidden = !p.paused;
    pausedNote.replaceChildren(el("span", { class: "dot" }), "Paused: agents answer messages but don't pick up tasks. ",
      el("button", { type: "button", class: "link-btn", onclick: () => projectAction("resume") }, "Start team"));
    const matches = taskMatcher(state.query);
    const passes = (t) => (!state.agentFilter || t.assigneeId === state.agentFilter) && matches(t);
    // only in Done are tasks grouped (tree or work thread, from the finished tasks); in
    // the other columns each task has its own card, in its status column
    const single = (t) => ({ root: t, subs: [], follows: [] });
    const groups = [
      ...p.tasks.filter((t) => t.status !== "done" && t.status !== "archived").map(single),
      ...doneGroups(taskGroups(p.tasks)),
    ].filter((g) => passes(g.root) || g.subs.some((s) => passes(s.task)));
    // in each column, the most recent first: the last activity in the group (the root or
    // any other member); on a tie, the task created later (higher number)
    const lastActivity = (g) => Math.max(Date.parse(g.root.updatedAt) || 0,
      ...g.subs.map((s) => Date.parse(s.task.updatedAt) || 0));
    for (const g of groups) g.last = lastActivity(g);
    groups.sort((a, b) => b.last - a.last || b.root.number - a.root.number);
    // a task's column, as a key: a task that waits / works / is blocked in a stage sits in the stage's
    // column; the rest by status (Review also holds the tasks that went through stages and wait for the decision)
    const colKey = (t) => {
      if (t.stageId && t.status !== "review" && t.status !== "done" && stages.some((s) => s.id === t.stageId)) return "s" + t.stageId;
      return "c" + COLUMNS.findIndex((c) => c.statuses.includes(t.status));
    };
    for (const g of groups) g.key = colKey(g.root);
    const inCol = (key) => groups.filter((g) => g.key === key);
    count.textContent = p.total ? `${p.done} of ${p.total} done` : "No tasks yet";
    // replaceChildren does not ignore false (el() does): we filter ourselves
    // the buttons open and close their panel (the columns editor or the task form)
    const toggle = (id, label, onclick) => el("button", {
      type: "button", class: "btn ghost small" + (boardPanel === id ? " active" : ""),
      "aria-pressed": String(boardPanel === id), onclick,
    }, label);
    // Deleted (N): only when there are deleted tasks (or the panel is open, so it can be closed)
    const archived = p.archived || 0;
    boardTools.replaceChildren(...[
      archived > 0 || boardPanel === "deleted" ? toggle("deleted", archived ? `Deleted (${archived})` : "Deleted", toggleDeleted) : null,
      toggle("recurring", "\u21bb Recurring", toggleRecurring), toggle("stages", "Columns", toggleStages),
    ].filter(Boolean));
    board.className = "board" + (stages.length ? " stages-board" : "");
    // drop targets: Queued, the stages and Done; In progress and Review receive tasks only through the agents' work
    const std = (i) => {
      const c = COLUMNS[i];
      const last = i === COLUMNS.length - 1;
      return column(c.title, inCol("c" + i), byId, null,
        { add: i === 0, page: last, target: i === 0 ? "queued" : last ? "done" : null });
    };
    board.replaceChildren(
      std(0), std(1),
      ...stages.map((s) => column(s.name, inCol("s" + s.id), byId, s, { add: true, target: "stage:" + s.id })),
      std(2), std(3));
    boardHint.hidden = stages.length > 0;
  }

  // doneGroups: the groups in Done, from the complete groups (tree + thread): only the finished members remain.
  // If the root is not finished, the card is the first finished member (by number), and the rest sit under it.
  // A member whose parent is not in the group (it is open) is not indented: the depth would lie.
  function doneGroups(all) {
    const out = [];
    for (const g of all) {
      let subs = g.subs.filter((s) => s.task.status === "done");
      let root = g.root;
      let follows = g.follows.filter((t) => t.status === "done");
      if (root.status !== "done") {
        if (!subs.length) continue;
        const [first, ...rest] = [...subs].sort((a, b) => a.task.number - b.task.number);
        root = first.task;
        subs = rest;
        follows = [];
      }
      const ids = new Set([root.id, ...subs.map((s) => s.task.id)]);
      subs = subs.map((s) => (s.follow || ids.has(s.task.parentTaskId) ? s : { ...s, depth: 0 }));
      out.push({ root, subs, follows });
    }
    return out;
  }

  // column: a board column; items are groups (root + its descendants).
  // opts.add: "+ Add a task" under the cards; opts.page: shows only the first state.doneShown cards.
  // opts.target: what it means to drop a card here ("queued" | "done" | "stage:<id>"); missing = it does not accept cards.
  function column(title, items, byId, stage, opts = {}) {
    const agents = stage ? stage.agentIds.map((id) => byId.get(id)).filter(Boolean) : [];
    const visible = opts.page && !state.query.trim() ? items.slice(0, state.doneShown) : items; // with a search: all
    const hidden = items.length - visible.length;
    const target = opts.target || null;
    return el("div", {
      class: "col" + (items.length ? "" : " empty-col"),
      "data-target": target || "", "data-title": title,
      // preventDefault on dragover = a card can be dropped here
      ondragover: (e) => {
        if (stageDrag && stage) { stageDragOver(e, stage); return; }
        if (!dragging) return;
        dragOver = e.currentTarget; // the column under the card (for the refusal reason at dragend)
        if (moveAction(dragging, target).ok) e.preventDefault();
      },
      ondragleave: (e) => {
        if (stageDrag && !e.currentTarget.contains(e.relatedTarget)) e.currentTarget.classList.remove("col-drop-before", "col-drop-after");
        if (!e.currentTarget.contains(e.relatedTarget) && dragOver === e.currentTarget) dragOver = null; },
      ondrop: async (e) => {
        e.preventDefault();
        if (stageDrag) { if (stage) dropStage(stage); return; }
        const t = dragging;
        const inPlace = dragFrom === e.currentTarget; // dropped on the column it left from
        endDrag();
        if (t && await moveTask(t, target, askReason, { confirmUnblock: inPlace })) reload();
      },
    },
      el("div", stage ? {
        class: "col-head col-head-drag", draggable: "true", title: "Drag to reorder your columns",
        ondragstart: (e) => {
          // own type: the card handlers ignore it (they read only `dragging`)
          e.dataTransfer.setData("application/x-hobstack-stage", String(stage.id));
          e.dataTransfer.effectAllowed = "move";
          stageDrag = stage.id;
          e.currentTarget.closest(".col").classList.add("col-dragging");
        },
        ondragend: () => endStageDrag(),
      } : { class: "col-head" },
        el("span", { class: "col-title" }, title, stage?.kind === "check" && el("span", { class: "tag col-kind" }, "check")),
        el("span", { class: "col-count" }, items.length)),
      stage && el("div", { class: "col-agents" },
        agents.length ? agents.map((a) => avatar(a.name, kindOf(a), 18)) : el("span", { class: "badge-blocked" }, "no agents")),
      el("div", { class: "col-cards" },
        visible.map((g) => groupCard(g, byId)),
        hidden > 0 ? el("button", {
          type: "button", class: "col-more",
          onclick: () => { state.doneShown = Infinity; renderBoard(); },
        }, `Show ${hidden} more`) : null,
        opts.add ? el("button", { type: "button", class: "col-add", onclick: () => newTaskFromTop(stage?.id || null) }, "+ Add a task") : null));
  }

  // own columns dragged by their header: the indicator shows on which side of the target the column lands
  function stageDragOver(e, stage) {
    e.preventDefault();
    const stages = state.project.stages || [];
    const from = stages.findIndex((s) => s.id === stageDrag), to = stages.findIndex((s) => s.id === stage.id);
    const col = e.currentTarget;
    col.classList.toggle("col-drop-before", from > to);
    col.classList.toggle("col-drop-after", from < to);
  }

  function endStageDrag() {
    if (!stageDrag) return;
    stageDrag = null;
    board.querySelectorAll(".col-dragging, .col-drop-before, .col-drop-after").forEach((c) =>
      c.classList.remove("col-dragging", "col-drop-before", "col-drop-after"));
    if (boardStale) renderBoard();
  }

  // dropStage: the new order is saved like the Columns panel does (names, kinds and agents unchanged)
  async function dropStage(target) {
    const p = state.project;
    const next = moveStage(p.stages || [], stageDrag, target.id);
    endStageDrag();
    if (!next) return;
    try {
      await api(`/api/projects/${p.id}/stages`, { method: "PUT", body: {
        stages: next.map((s) => ({ id: s.id, name: s.name, kind: s.kind, agentIds: s.agentIds })),
      } });
    } catch (err) {
      toast(err.message);
    }
    reload();
  }

  // taskGroups: the board's groups. First the trees: the roots (without a parent, with a missing parent
  // or in a cycle) and all their descendants, at any depth. Then the work threads: a tree
  // whose root has a threadId to another task in the project goes into the group of that task's
  // tree (follow-up). Returns [{ root, subs: [{ task, depth, follow }], follows }]
  // in the order of the tasks received; follows are the roots of the follow-ups, by number.
  function taskGroups(tasks) {
    const byTask = new Map(tasks.map((t) => [t.id, t]));
    const kids = new Map(); // parent -> its children
    const tops = [];
    for (const t of tasks) {
      if (t.parentTaskId && t.parentTaskId !== t.id && byTask.has(t.parentTaskId)) {
        if (!kids.has(t.parentTaskId)) kids.set(t.parentTaskId, []);
        kids.get(t.parentTaskId).push(t);
      } else {
        tops.push(t);
      }
    }
    const seen = new Set();
    const treeOf = new Map(); // task -> its tree
    const walk = (id, depth, out) => {
      for (const c of kids.get(id) || []) {
        if (seen.has(c.id)) continue;
        seen.add(c.id);
        out.push({ task: c, depth });
        walk(c.id, depth + 1, out);
      }
    };
    const tree = (root) => {
      seen.add(root.id);
      const subs = [];
      walk(root.id, 0, subs);
      const tr = { root, subs };
      treeOf.set(root.id, tr);
      for (const s of subs) treeOf.set(s.task.id, tr);
      return tr;
    };
    const trees = tops.map(tree);
    // cycle in parent_task_id (corrupt data): what was not touched becomes a root, so we do not lose the task
    for (const t of tasks) if (!seen.has(t.id)) trees.push(tree(t));

    // hostOf: the tree into whose group a tree goes. thread_id is always canonical (the start
    // of the thread), but if the target is itself a follow-up we go further up; a missing target
    // stops the climb (the last tree found is the host). A cycle in thread_id (corrupt data):
    // the host is the tree in the cycle with the lowest root number, the same for all
    // trees that reach the cycle, so exactly one hosts the rest.
    const hostOf = (tr) => {
      const path = [tr];
      for (;;) {
        const cur = path[path.length - 1];
        const target = cur.root.threadId && byTask.get(cur.root.threadId);
        const next = target && treeOf.get(target.id);
        if (!next) return cur;
        const at = path.indexOf(next);
        if (at >= 0) {
          return path.slice(at).reduce((a, b) => (b.root.number < a.root.number ? b : a));
        }
        path.push(next);
      }
    };
    const followers = new Map(); // host tree -> the follow-up trees
    for (const tr of trees) {
      const host = hostOf(tr);
      if (host === tr) continue;
      if (!followers.has(host)) followers.set(host, []);
      followers.get(host).push(tr);
    }
    const groups = [];
    const shown = new Set(); // the trees already put in a group
    const emit = (tr, fs) => {
      fs.sort((a, b) => a.root.number - b.root.number);
      const subs = [...tr.subs];
      shown.add(tr);
      for (const f of fs) {
        shown.add(f);
        subs.push({ task: f.root, depth: 0, follow: true });
        for (const s of f.subs) subs.push({ task: s.task, depth: s.depth + 1 });
      }
      groups.push({ root: tr.root, subs, follows: fs.map((f) => f.root) });
    };
    for (const tr of trees) {
      if (hostOf(tr) !== tr) continue; // it is already in its thread's group
      emit(tr, followers.get(tr) || []);
    }
    // safety net: an untouched tree (it should not happen) becomes its own group, so we do not lose tasks
    for (const tr of trees) if (!shown.has(tr)) emit(tr, []);
    return groups;
  }

  // groupCard: the root's card plus "▸ 3 more done", which expands the rest of the members as compact
  // rows (only Done is grouped); a click on a row opens the task modal (like a card)
  function groupCard(g, byId) {
    const members = new Set([g.root.id, ...g.subs.map((s) => s.task.id)]);
    const card = cardWrap(g.root, taskCard(g.root, byId.get(g.root.assigneeId), byId, members));
    if (!g.subs.length) return card;
    const n = g.subs.length;
    const label = (open) => `${open ? "\u25be" : "\u25b8"} ${n} more done`;
    const listId = `task-subs-${g.root.id}`;
    const list = el("ul", { class: "task-subs", id: listId, hidden: !subsOpen.has(g.root.id) },
      g.subs.map(({ task, depth, follow }) => {
        const who = byId.get(task.assigneeId);
        // follow: the root of a follow-up in the thread (visually separated from the row above)
        return el("li", { style: `--depth:${depth}`, class: follow ? "follow" : null },
          el("button", {
            type: "button", class: "task-sub", "data-sub-id": task.id,
            onclick: () => { location.hash = `#/p/${projectId}/tasks/${task.id}`; },
          },
            el("span", { class: "task-id" }, ref(task)),
            el("span", { class: "task-sub-title" }, task.title),
            who ? el("span", { class: "hint" }, who.name) : null,
            el("span", { class: `pill pill-task-${task.status}` }, SUB_STATUS[task.status] || task.status)));
      }));
    const btn = el("button", {
      type: "button", class: "subs-toggle", "aria-controls": listId, "aria-expanded": String(subsOpen.has(g.root.id)),
      onclick: () => {
        if (subsOpen.has(g.root.id)) subsOpen.delete(g.root.id); else subsOpen.add(g.root.id);
        const open = subsOpen.has(g.root.id);
        list.hidden = !open;
        btn.setAttribute("aria-expanded", String(open));
        btn.textContent = label(open);
      },
    }, label(subsOpen.has(g.root.id)));
    const head = el("div", { class: "subs-head" }, btn);
    return el("div", { class: "task-group" }, card, head, list);
  }

  // boardPanel: what is open above the board: null, "stages", "task" or "recurring"
  function showPanel(id, node) {
    boardPanel = node ? id : null;
    if (boardPanel !== "recurring") recurring = null;
    editorSlot.replaceChildren(...(node ? [node] : []));
    renderBoard(); // the buttons' state
  }
  const closePanel = () => showPanel(null, null);

  function toggleStages() {
    if (boardPanel === "stages") return closePanel();
    showPanel("stages", stagesEditor({
      project: state.project,
      onSaved: async () => { closePanel(); await reload(); },
      onClose: closePanel,
    }));
  }

  function toggleRecurring() {
    if (boardPanel === "recurring") return closePanel();
    recurring = recurringPanel({ projectId, project: state.project, assignable, onClose: closePanel, onChanged: reload });
    showPanel("recurring", recurring.el);
  }

  // toggleDeleted: the panel with the deleted tasks (Restore)
  function toggleDeleted() {
    if (boardPanel === "deleted") return closePanel();
    openDeleted();
  }
  // openDeleted: (re)opens the panel with a fresh list (also after a Delete / Undo done elsewhere)
  function openDeleted() {
    showPanel("deleted", deletedPanel({ projectId, onClose: closePanel, onChanged: reload }).el);
  }

  // ---------- move, card menu, delete ----------

  // startDrag: the columns show where the card can be dropped (drop-ok) and where not (drop-no, with the reason)
  // The column the card leaves from (from) stays unchanged when it does not accept it (dropped there, it does not move);
  // a task blocked in its stage sees it as a target (there = Unblock).
  function startDrag(t, from = null) {
    closeCardMenu();
    dragging = t;
    dragFrom = from;
    dragOver = null;
    for (const col of board.querySelectorAll(".col")) {
      const a = moveAction(t, col.dataset.target || null);
      if (col === from && !a.ok) continue;
      col.classList.add(a.ok ? "drop-ok" : "drop-no");
      col.title = a.ok ? `${a.label} T-${t.number}` : a.why;
    }
  }
  function endDrag() {
    if (!dragging) return;
    dragging = dragFrom = dragOver = null;
    for (const col of board.querySelectorAll(".col")) { col.classList.remove("drop-ok", "drop-no"); col.removeAttribute("title"); }
    if (boardStale) renderBoard();
  }

  // dropTargets: the board's columns that accept cards ({ target, title }), in on-screen order
  function dropTargets() {
    return [...board.querySelectorAll(".col")]
      .filter((c) => c.dataset.target)
      .map((c) => ({ target: c.dataset.target, title: c.dataset.title }));
  }

  // cardWrap: the card plus the "⋯" button (a button cannot sit inside another button, so they sit side by side)
  function cardWrap(t, card) {
    const btn = el("button", {
      type: "button", class: "card-menu-btn", "aria-label": "Task actions", title: "Task actions",
      "aria-haspopup": "menu", "aria-expanded": "false",
      onclick: (e) => { e.stopPropagation(); openCardMenu(t, btn); },
    }, "⋯");
    return el("div", { class: "card-wrap" }, card, btn);
  }

  // stopItem: "Stop" on a task in progress (or queued, not yet started), "Resume" on a stopped one; otherwise nothing.
  function stopItem(t, pick) {
    if (t.status === "queued" && t.stopped) {
      return el("button", { type: "button", role: "menuitem", onclick: pick(() => taskAction(t, "resume")) }, "Resume");
    }
    const working = (state.project.agents || []).some((a) => a.workingTaskId === t.id);
    if (working || t.status === "queued") {
      return el("button", { type: "button", role: "menuitem", onclick: pick(() => taskAction(t, "stop")) }, "Stop");
    }
    return null;
  }

  // openCardMenu: the card's menu (Move to… / Delete); closes on Esc, click outside, scroll and after a choice.
  // It sits on document.body with position: fixed, so it is not clipped by the scrolling board.
  function openCardMenu(t, btn) {
    const again = cardMenu?.btn === btn;
    closeCardMenu();
    if (again) return; // a second click on the same ⋯ only closes
    const pick = (fn) => async () => { closeCardMenu(); await fn(); };
    const cols = dropTargets();
    const targets = cols.map((c) => ({ ...c, a: moveAction(t, c.target) })).filter((c) => c.a.ok);
    const sub = el("div", { class: "card-menu-sub", role: "group", "aria-label": "Move to", hidden: true },
      targets.length
        ? targets.map((c) => el("button", {
          type: "button", role: "menuitem",
          onclick: pick(async () => { if (await moveTask(t, c.target, askReason, { confirmUnblock: true })) reload(); }),
        }, `${c.a.label} → ${c.title}`))
        : el("span", { class: "card-menu-note" }, moveAction(t, cols[0]?.target || null).why));
    const moveBtn = el("button", {
      type: "button", role: "menuitem", "aria-expanded": "false",
      onclick: () => {
        sub.hidden = !sub.hidden;
        moveBtn.setAttribute("aria-expanded", String(!sub.hidden));
        place(); // the open list may no longer fit under the button
        if (!sub.hidden) sub.querySelector("button")?.focus();
      },
    }, "Move to…");
    const menu = el("div", { class: "card-menu", role: "menu", "aria-label": `Actions for T-${t.number}` },
      stopItem(t, pick),
      moveBtn, sub,
      el("button", { type: "button", role: "menuitem", class: "danger", onclick: pick(() => deleteTask(t)) }, "Delete"));
    document.body.append(menu);
    // place: under the button, aligned to its right; if it does not fit below it opens above.
    // It stays on screen (8px margin); taller than the screen -> it scrolls inside.
    function place() {
      const m = 8, gap = 4;
      const r = btn.getBoundingClientRect();
      const vh = window.innerHeight;
      menu.style.maxHeight = "";
      menu.style.overflowY = "";
      menu.style.top = "0px";
      const w = menu.offsetWidth;
      menu.style.left = `${Math.max(m, Math.min(r.right - w, window.innerWidth - w - m))}px`;
      let h = menu.offsetHeight;
      if (h > vh - 2 * m) {
        menu.style.maxHeight = `${vh - 2 * m}px`;
        menu.style.overflowY = "auto";
        h = vh - 2 * m;
      }
      let top = r.bottom + gap;
      if (top + h > vh - m) {
        // above: the menu's bottom edge 4px above the button
        const above = r.top - gap - h;
        top = above >= m ? above : Math.max(m, vh - m - h);
      }
      menu.style.top = `${top}px`;
    }
    place();
    btn.setAttribute("aria-expanded", "true");
    const onDown = (e) => { if (!menu.contains(e.target) && e.target !== btn) closeCardMenu(); };
    const onKey = (e) => { if (e.key === "Escape") { e.preventDefault(); closeCardMenu(); btn.focus(); } };
    const onScroll = (e) => { if (!menu.contains(e.target)) closeCardMenu(); };
    document.addEventListener("mousedown", onDown, true);
    document.addEventListener("keydown", onKey);
    window.addEventListener("scroll", onScroll, true);
    window.addEventListener("resize", closeCardMenu);
    cardMenu = {
      btn,
      close() {
        document.removeEventListener("mousedown", onDown, true);
        document.removeEventListener("keydown", onKey);
        window.removeEventListener("scroll", onScroll, true);
        window.removeEventListener("resize", closeCardMenu);
        menu.remove();
        btn.setAttribute("aria-expanded", "false");
      },
    };
    moveBtn.focus();
  }
  function closeCardMenu() {
    if (!cardMenu) return;
    const m = cardMenu;
    cardMenu = null;
    m.close();
    if (boardStale) renderBoard();
  }

  // askReason: the window for Send back / Reopen; returns the (non-empty) text or null on Cancel.
  // opts.optional (the confirmation at Unblock): the note may be missing, then it returns "".
  function askReason(label, t, opts = {}) {
    return new Promise((resolve) => {
      const text = el("textarea", {
        rows: 4, "aria-label": opts.optional ? "Note (optional)" : "Reason",
        placeholder: opts.optional ? "Optional: anything the agent should know before it resumes." : "What should change? The agent reads this.",
      });
      const ok = el("button", { type: "submit", class: "btn primary" }, label);
      const titleId = `reason-${t.id}`;
      const form = el("form", {
        class: "reason-form",
        onsubmit: (e) => {
          e.preventDefault();
          const v = text.value.trim();
          if (!v && !opts.optional) { text.focus(); return; }
          done(v);
        },
      },
        el("h2", { id: titleId }, `${label} T-${t.number}`),
        el("p", { class: "hint" }, t.title),
        opts.optional ? el("p", { class: "hint" }, "The task goes back to work. A note is optional; it becomes the agent's feedback.") : null,
        text,
        el("div", { class: "actions" }, el("span", { class: "grow" }),
          el("button", { type: "button", class: "btn ghost", onclick: () => done(null) }, "Cancel"), ok));
      const dialog = el("div", { class: "modal reason-modal", role: "dialog", "aria-modal": "true", "aria-labelledby": titleId }, form);
      const overlay = el("div", { class: "modal-overlay" }, dialog);
      let downOnOverlay = false;
      overlay.addEventListener("mousedown", (e) => { downOnOverlay = e.target === overlay; });
      overlay.addEventListener("click", (e) => { if (downOnOverlay && e.target === overlay) done(null); });
      const onKey = (e) => { if (e.key === "Escape") { e.preventDefault(); done(null); } };
      document.addEventListener("keydown", onKey);
      document.body.append(overlay);
      text.focus();
      function done(v) {
        document.removeEventListener("keydown", onKey);
        overlay.remove();
        resolve(v);
      }
    });
  }

  // deleteTask: deletes (archives) the task with its sub-tasks, after confirmation; toast with Undo.
  // Used by the card menu and by the modal (actions.deleteTask). Returns true if it was deleted.
  async function deleteTask(t) {
    const tasks = state.project.tasks || [];
    // the sub-tasks in the group, at any depth (the server archives the whole tree)
    const subs = new Set();
    for (let grew = true; grew;) {
      grew = false;
      for (const x of tasks) {
        if (x.id !== t.id && !subs.has(x.id) && (x.parentTaskId === t.id || subs.has(x.parentTaskId))) { subs.add(x.id); grew = true; }
      }
    }
    const ids = new Set([t.id, ...subs]);
    const busy = (state.project.agents || []).find((a) => ids.has(a.workingTaskId));
    const n = subs.size;
    let msg = `Delete T-${t.number}` + (n ? ` and its ${n} ${n === 1 ? "subtask" : "subtasks"}` : "") +
      `? You can restore ${n ? "them" : "it"} from Deleted.`;
    if (busy) msg += `\n${busy.name} is working on it; the run will be stopped.`;
    if (!confirm(msg)) return false;
    try {
      await api(`/api/tasks/${t.id}`, { method: "DELETE" });
    } catch (err) { toast(err.message); return false; }
    toast(`Deleted T-${t.number}`, "ok", { label: "Undo", onClick: async () => {
      try {
        await api(`/api/tasks/${t.id}/restore`, { method: "POST" });
        await reload();
        if (boardPanel === "deleted") openDeleted();
      } catch (err) { toast(err.message); }
    } });
    await reload();
    if (boardPanel === "deleted") openDeleted();
    return true;
  }

  // the agents that can take a task: the linked ones; in a stage, only those in the stage
  function assignable(stageId) {
    const p = state.project;
    const stage = stageId && (p.stages || []).find((s) => s.id === stageId);
    return p.agents.filter((a) => !a.detached && (!stage || stage.agentIds.includes(a.id)));
  }

  // toggleTaskForm: the New task form. Assignee: an agent (standard path) or a stage ("stage:<id>",
  // the first free agent in the stage takes it); stageId preselects the stage.
  function toggleTaskForm(stageId = null) {
    if (boardPanel === "task") return closePanel();
    const p = state.project;
    const stages = p.stages || [];
    const title = el("input", { type: "text", maxlength: 200, placeholder: "e.g. Login page", required: true });
    const description = el("textarea", { rows: 3, placeholder: "What needs to be done, acceptance criteria (optional)" });
    const agentOptions = assignable(null).map((a) => el("option", { value: a.id }, a.name + (a.role ? " \u00b7 " + a.role : "")));
    const who = el("select", { onchange: () => { whoHint.textContent = assignHint(); } },
      stages.length ? el("optgroup", { label: "Agent" }, agentOptions) : agentOptions,
      stages.length ? el("optgroup", { label: "Column (first free agent)" },
        stages.map((s) => el("option", { value: "stage:" + s.id }, s.name + (s.agentIds.length ? "" : " \u00b7 no agents")))) : null);
    if (stageId && stages.some((s) => s.id === stageId)) who.value = "stage:" + stageId;
    const pickedStage = () => (who.value.startsWith("stage:") ? Number(who.value.slice(6)) : 0);
    const end = p.autonomy ? "the root lead decides at the end (full autonomy)." : "you decide at the end.";
    const assignHint = () => {
      const st = stages.find((s) => s.id === pickedStage());
      return (st ? `The task enters ${st.name} and moves through the next columns; ` : "The agent picks it up automatically; ") + end;
    };
    const whoHint = el("span", {}, assignHint());
    // the files for the agent: picked with the button or dragged onto the form, sent multipart on Add
    const files = [];
    const fileList = el("ul", { class: "tf-files" });
    const picker = el("input", { type: "file", multiple: true, hidden: true, class: "tf-picker",
      onchange: () => { addFiles(picker.files); picker.value = ""; } });
    const attach = el("div", { class: "tf-attach" },
      el("button", { type: "button", id: "tf-attach-btn", class: "btn small", onclick: () => picker.click() }, "\u{1F4CE} Attach files"),
      el("span", { class: "hint" }, "or drop or paste them on this form. The agent reads them with the task."), picker);
    const addBtn = el("button", { type: "submit", class: "btn primary" }, "Add");
    const form = el("form", { class: "section task-form", onsubmit: submit },
      el("h2", {}, "New task"),
      field("Title", title), field("Description", description),
      el("div", { class: "field" }, el("label", { for: "tf-attach-btn" }, "Files"), attach, fileList),
      field("Assignee", who, whoHint),
      el("div", { class: "actions" }, el("span", { class: "grow" }),
        el("button", { type: "button", class: "btn", onclick: closePanel }, "Cancel"), addBtn));
    setupDrop(form, addFiles);
    onPasteFiles(form, addFiles);
    showPanel("task", form);
    title.focus();

    function addFiles(list) {
      for (const f of Array.from(list)) {
        if (!files.some((x) => x.name === f.name && x.size === f.size)) files.push(f);
      }
      drawFiles();
    }
    function drawFiles() {
      fileList.replaceChildren(...files.map((f, i) => el("li", { class: "tf-file" },
        fileThumb(f),
        el("span", { class: "tf-file-name", title: f.name }, f.name),
        el("span", { class: "hint" }, fileSize(f.size)),
        el("button", { type: "button", class: "tf-remove", "aria-label": `Remove ${f.name}`, title: "Remove",
          onclick: () => { releaseThumb(f); files.splice(i, 1); drawFiles(); } }, "\u00d7"))));
    }

    async function submit(e) {
      e.preventDefault();
      if (!title.value.trim()) return;
      addBtn.disabled = true;
      const path = `/api/projects/${projectId}/tasks`;
      try {
        if (files.length) {
          const fd = new FormData();
          fd.append("title", title.value.trim());
          fd.append("description", description.value.trim());
          fd.append("assigneeId", String(Number(who.value) || 0));
          fd.append("stageId", String(pickedStage()));
          for (const f of files) fd.append("files", f);
          await upload(path, fd);
        } else {
          await api(path, { method: "POST", body: {
            title: title.value.trim(), description: description.value.trim(), assigneeId: Number(who.value) || 0,
            stageId: pickedStage(),
          } });
        }
        closePanel();
        files.forEach(releaseThumb);
        await reload();
      } catch (err) {
        toast(err.message);
        addBtn.disabled = false;
      }
    }
  }

  function fileSize(n) {
    if (n < 1024) return `${n} B`;
    if (n < 1 << 20) return `${(n / 1024).toFixed(1)} KB`;
    return `${(n / (1 << 20)).toFixed(1)} MB`;
  }

  // assign: the user moves a waiting or blocked task to another agent
  async function assign(t, agentId) {
    try {
      await api(`/api/tasks/${t.id}/assign`, { method: "POST", body: { agentId } });
      await reload();
      return true;
    } catch (err) { toast(err.message); await reload(); return false; }
  }

  // decide: the user decides a task they created, that arrived after the last stage.
  // feedback is required for send_back (written in the modal). Returns true if it succeeded.
  // answers: the answers to the task's questions ([{ id, choices, other }], from decide.js); Send back
  // needs text or at least one answer.
  async function decide(t, action, feedback = "", answers = []) {
    if (action === "send_back" && !feedback.trim() && !answers.length) {
      toast(`Write what needs to change in ${ref(t)}.`);
      return false;
    }
    try {
      await api(`/api/tasks/${t.id}/decide`, { method: "POST", body: { action, feedback, answers } });
      await reload();
      return true;
    } catch (err) { toast(err.message); return false; }
  }

  // stageName: who a task in review waits on (the assignee's reviewer, otherwise the creator, otherwise the boss)
  // In autonomous mode, a task from the board is decided by the assignee's root (if it is not the assignee itself).
  function stageName(t, who, byId) {
    if (t.byUser && !state.project.autonomy) return "you";
    if (t.byUser && t.reviewStage !== "reviewer") {
      let root = who;
      for (const seen = new Set(); root?.parentId && !seen.has(root.id);) { seen.add(root.id); root = byId.get(root.parentId) || root; }
      return root && root.id !== who?.id ? root.name : "you";
    }
    const target = t.reviewStage === "reviewer"
      ? byId.get(who?.reviewerId)
      : byId.get(t.creatorId) || byId.get(who?.parentId);
    return target ? target.name : null;
  }

  // taskCard: the compact card on the board; click / Enter / Space opens the modal
  // (through the address, so refresh and Back work). On top the labels (linked project,
  // recurring), the title, a status line (who is working, who it waits on), at the bottom
  // T-<nr>, who and the files, with the assignee's avatar on the right.
  // relationTag: on an open card, whom the task belongs to (sub-task of T-3 / follow-up of T-3);
  // in Done the labels appear only when the parent / thread is not in the group (members = ids from the group)
  function relationTag(t, members) {
    const of = (id) => state.project.tasks.find((x) => x.id === id && !(t.status === "done" && members?.has(id)));
    const parent = t.parentTaskId && t.parentTaskId !== t.id ? of(t.parentTaskId) : null;
    if (parent) return el("span", { class: "label-tag", title: `Subtask of ${ref(parent)}: ${parent.title}` }, `\u21b3 ${ref(parent)}`);
    const start = t.threadId && t.threadId !== t.id ? of(t.threadId) : null;
    if (start) return el("span", { class: "label-tag", title: `Follow-up of ${ref(start)}: ${start.title}` }, `follow-up of ${ref(start)}`);
    return null;
  }

  // idleReason: why nobody is working now on an In progress task (the first reason that applies)
  function idleReason(t, who, byId, kids, stuck) {
    const p = state.project;
    const line = (cls, text) => el("span", { class: "task-line " + cls }, text);
    if ((p.questions || []).some((q) => q.taskId === t.id)) return line("warn", "Waiting for your answer");
    if ((p.access || []).some((r) => r.taskId === t.id)) return line("warn", "Waiting for your permission");
    const open = kids.filter((x) => x.status !== "done").sort((a, b) => a.number - b.number);
    if (open.length > 1) return line("idle", `Waiting on ${open.length} subtasks`);
    if (open.length === 1) {
      const sub = open[0], subWho = byId.get(sub.assigneeId);
      return line("idle", `Waiting on ${ref(sub)}` + (subWho ? ` \u00b7 ${subWho.name}` : ""));
    }
    if (p.paused) return line("idle", "Team paused");
    if (who && who.workingTaskId && who.workingTaskId !== t.id) {
      const other = p.tasks.find((x) => x.id === who.workingTaskId);
      return line("idle", other ? `${who.name} is busy on ${ref(other)}` : `${who.name} is busy`);
    }
    if (stuck) return line("idle", "No one is working on it");
    return line("idle", who ? `Waiting for ${who.name}` : "Waiting for an agent");
  }

  function taskCard(t, who, byId, members) {
    const blocked = t.status === "blocked";
    const stage = t.status === "review" ? stageName(t, who, byId) : null;
    const waiting = t.stageId && t.status === "queued"; // in a stage, the first free agent takes it
    const stuck = (state.project.stuck || []).some((s) => s.taskId === t.id);
    const decides = t.status === "review" && (state.project.userDecides || []).includes(t.id);
    // workingTaskId = the active run's task; any agent works, not only the assignee
    const worker = (state.project.agents || []).find((a) => a.workingTaskId === t.id);
    const working = !!worker;
    // progress on an open task with sub-tasks (the direct children)
    const kids = t.status === "done" ? [] : state.project.tasks.filter((x) => x.parentTaskId === t.id && x.id !== t.id);
    const kidsDone = kids.filter((x) => x.status === "done").length;
    let line = null;
    if (blocked) line = el("span", { class: "task-line bad" }, "Blocked");
    else if (t.status === "queued" && t.stopped) line = el("span", { class: "task-line warn", title: "You stopped it. Resume it from ⋯ or drag it to Queued." }, "Stopped by you");
    else if (working) line = el("span", { class: "task-line working" }, el("span", { class: "dot working" }), `${worker.name} \u00b7 working`);
    else if ((state.project.fillIns || []).some((f) => f.taskId === t.id)) line = el("span", { class: "task-line warn" }, "Waiting on you");
    // says what there is to do: Accept / Send back are in the modal (with the questions from Decide, if any)
    else if (decides) line = el("span", { class: "task-line warn", title: "Open the task to read the report and decide" }, "Your call: accept or send back");
    else if (stage) line = el("span", { class: "task-line warn" }, `With ${stage}`);
    else if (t.status === "in_progress") line = idleReason(t, who, byId, kids, stuck);
    const labels = [
      t.fromProject ? el("span", { class: "label-tag linked", title: `Requested by ${t.fromProject}` }, `\u2194 ${t.fromProject}`) : null,
      relationTag(t, members),
      t.recurringId ? el("span", { class: "label-tag recurring", title: "From a recurring task" }, "\u21bb recurring") : null,
      stuck ? el("span", { class: "label-tag stuck", title: "No one is moving this task" }, "stuck") : null,
    ].filter(Boolean);
    const files = t.filesChanged > 0 ? `${t.filesChanged} ${t.filesChanged === 1 ? "file" : "files"}` : null;
    return el("button", {
      type: "button", class: "task" + (blocked ? " is-blocked" : "") + (decides ? " is-yours" : ""), "data-task-id": t.id,
      onclick: () => { location.hash = `#/p/${projectId}/tasks/${t.id}`; },
      draggable: "true",
      ondragstart: (e) => {
        e.dataTransfer.effectAllowed = "move";
        // own type (not text/plain): dropped on the chat or on a field it does not paste the id; the board reads only `dragging`
        e.dataTransfer.setData("application/x-hobstack-task", String(t.id));
        startDrag(t, e.currentTarget.closest(".col"));
      },
      // dragend without a drop (the drop does endDrag first): dropped on a column that does not accept it -> the reason
      ondragend: () => {
        const why = dragging && dragOver && dragOver !== dragFrom ? moveAction(dragging, dragOver.dataset.target || null).why : null;
        endDrag();
        if (why) toast(why);
      },
    },
      labels.length ? el("span", { class: "task-labels" }, labels) : null,
      el("span", { class: "task-title" }, t.title),
      line,
      el("span", { class: "task-foot" },
        el("span", { class: "task-id" }, ref(t)),
        kids.length ? el("span", { class: "task-meta", title: "Subtasks done" }, `${kidsDone}/${kids.length} subtasks`) : null,
        t.attachments > 0 ? el("span", { class: "task-meta", title: `${t.attachments} attached ${t.attachments === 1 ? "file" : "files"}` }, `📎 ${t.attachments}`) : null,
        waiting ? el("span", { class: "task-meta" }, "queued in stage")
          : files ? el("span", { class: "task-meta" }, files)
          : who && !working ? el("span", { class: "task-meta" }, who.name) : null,
        el("span", { class: "grow" }),
        waiting || !who
          ? el("span", { class: "avatar empty", style: "--size:24px", title: "Unassigned" })
          : el("span", { title: who.name, class: "task-avatar" }, avatar(who.name, kindOf(who), 24))));
  }

  // syncModal: opens / closes the modal by the taskId from the address
  function syncModal(taskId) {
    if (modal && modal.taskId === taskId) return;
    const closed = modal?.taskId ?? null;
    // a link from Flow moves the modal to another task: we stay on Flow, with the steps expanded
    const keepFlow = taskId && modal?.tab() === "flow" ? { initialTab: "flow", flowOpen: modal.flowOpen } : {};
    modal?.destroy();
    modal = null;
    if (taskId && !gone()) {
      modal = taskModal({
        projectId, taskId, project: state.project, info, ...keepFlow,
        onClose: () => { location.hash = `#/p/${projectId}/tasks`; },
        actions: {
          taskAction, decide, assign, assignable, deleteTask,
          // "Watch live": closes the modal and opens only the agent's chat, on the current page (not on Team)
          watchAgent: (agentId) => {
            window.addEventListener("hashchange", () => {
              state.panel = "chat";
              setDrawer(true);
              select(agentId, "chat");
              renderHeader();
            }, { once: true });
            location.hash = `#/p/${projectId}/tasks`;
          },
          // closes the modal (through the address) and opens the Recurring panel
          openRecurring: () => {
            if (boardPanel !== "recurring") toggleRecurring();
            // after the modal closes (focus returns to the card), we move focus to the panel
            window.addEventListener("hashchange", () => recurring?.el.querySelector("button:not([hidden])")?.focus(), { once: true });
            location.hash = `#/p/${projectId}/tasks`;
          },
          waitingOn: (t) => {
            const byId = new Map(state.project.agents.map((a) => [a.id, a]));
            return stageName(t, byId.get(t.assigneeId), byId);
          },
        },
      });
      return;
    }
    // focus returns to the closed task's card
    if (closed) board.querySelector(`[data-task-id="${closed}"]`)?.focus();
  }

  // syncHistory: opens / closes Run history by the recurringId from the address
  function syncHistory(recurringId) {
    if (runHistory && runHistory.recurringId === recurringId) return;
    runHistory?.destroy();
    runHistory = null;
    if (!recurringId || gone()) return;
    runHistory = recurringHistory({
      projectId, recurringId,
      onClose: () => { location.hash = `#/p/${projectId}/tasks`; },
      // Edit: closes the modal (through the address), then opens the Recurring panel with the task's form
      onEdit: (rec) => {
        window.addEventListener("hashchange", () => {
          if (boardPanel !== "recurring") toggleRecurring();
          recurring?.edit(rec);
        }, { once: true });
        location.hash = `#/p/${projectId}/tasks`;
      },
    });
  }

  function firstRootId() {
    return state.project.agents.find((a) => a.isRoot)?.id ?? state.project.agents[0]?.id ?? null;
  }

  function selectedAgent() {
    return state.project.agents.find((a) => a.id === state.selected);
  }

  function renderConsoleHead() {
    const a = selectedAgent();
    if (!a) return;
    const isLead = kindOf(a) === "lead";
    const boss = state.project.agents.find((x) => x.id === a.parentId);
    const model = (info.models || []).find((m) => m.id === a.model)?.label.replace(/ \(latest\)$/, "") || a.model;
    const status = (a.status || "Idle").toLowerCase();
    const cur = a.currentTask;
    consoleHead.replaceChildren(
      avatar(a.name, kindOf(a), 40),
      el("div", { class: "console-who" },
        el("div", { class: "member-name" }, a.name),
        el("div", { class: "member-sub" }, [a.role, a.detached ? "detached" : boss ? `reports to ${boss.name}` : "reports to you",
          a.effort ? `${model} (${effortLabel(a.effort).toLowerCase()} effort)` : model]
          .filter(Boolean).join(" \u00b7 ")),
        contextCounter(a)),
      el("span", { class: "agent-status " + status },
        el("span", { class: "dot " + status }),
        a.status || "Idle", cur ? ` \u00b7 T-${cur.number}` : null),
      a.detached ? null : el("button", {
        type: "button", class: "btn ghost small new-chat", title: "Start a fresh session; earlier messages stay saved",
        onclick: () => newChat(a),
      }, "New chat"));
    threadHint.textContent = a.detached
      ? "Detached: not working. Link it on the canvas to You or to a lead."
      : !boss
        ? "Direct thread. Give it goals here and it delegates to its team."
        : `Direct thread. ${boss.name} is copied on what you write.`;
    input.placeholder = a.detached ? "Link the agent to message it" : isLead ? `Write to ${a.name}...` : `Message ${a.name}...`;
    const qa = (label, onclick, title) => el("button", { type: "button", class: "quick", onclick, title }, label);
    quick.replaceChildren(...(a.detached ? [] : [
      qa("Ask for status", () => sendText(`What's your status? Briefly: what you're working on, what's blocked, what's next.`), "Sends a short status question"),
      qa("Give a task", () => giveTask(a.id), `New task assigned to ${a.name}`),
      cur ? qa(`Open T-${cur.number}`, () => { location.hash = `#/p/${projectId}/tasks/${cur.id}`; }, cur.title) : null,
    ].filter(Boolean)));
    input.disabled = sendBtn.disabled = clip.disabled = !!a.detached;
    note.textContent = state.project.paused ? "The team is paused: agents answer your messages but don't pick up tasks until you start it." : "";
  }

  // contextCounter: the context chip of the agent's chat session (hidden while we know nothing)
  function contextCounter(a) {
    return contextChip(a.contextTokens, a.contextWindow, state.project.contextLimit || 0,
      "Tokens the agent's chat session carries into every turn.");
  }

  // ---------- thread ----------
  // select: switches the agent in the panel; panel ("details"/"chat") also picks the panel's tab
  async function select(id, panel) {
    if (id !== state.selected) {
      if (!leaveEditor()) { renderTeam(); return; }
      clearPending();
    }
    const changed = id !== state.selected;
    state.selected = id;
    if (panel) state.panel = panel;
    renderTabs();
    renderTeam();
    renderStrip();
    renderConsoleHead();
    renderChatQuestion();
    renderChatShare();
    renderDetails();
    syncHash();
    if (!changed) return;
    await loadThread();
    syncLive();
  }

  async function loadThread() {
    const id = state.selected;
    if (!id) return;
    // by default only the current chat (since the last "New chat"); "Earlier messages" brings everything
    const all = state.showAllFor === id;
    const data = all ? { messages: await api(`/api/agents/${id}/messages`), earlier: 0 }
      : await api(`/api/agents/${id}/messages?chat=1`);
    if (gone() || id !== state.selected) return; // the selection changed in the meantime
    stopLive();
    state.seen = new Set();
    paths.reset(); // another agent or reloaded chat: the files may have changed
    thread.replaceChildren();
    if (data.earlier > 0) {
      thread.append(el("button", {
        type: "button", class: "btn small earlier",
        onclick: async () => { state.showAllFor = id; await loadThread(); syncLive(); },
      }, `Earlier messages (${data.earlier})`));
    }
    if (!data.messages.length) thread.append(el("div", { class: "empty" }, "No messages yet."));
    data.messages.forEach(addMessage);
    scrollDown(true);
  }

  // newChat: a new Claude session with the agent; the history stays saved (Earlier messages)
  async function newChat(a) {
    if (!confirm(`Start a new chat with ${a.name}? ${a.name} starts a fresh session and forgets this conversation. Earlier messages stay saved.`)) return;
    try {
      await api(`/api/agents/${a.id}/new-chat`, { method: "POST" });
      if (state.selected !== a.id) return;
      state.showAllFor = null;
      state.panel = "chat"; // the new chat is seen immediately, even if Details was open
      renderTabs();
      syncHash();
      await loadThread();
      syncLive();
    } catch (err) { toast(err.message); }
  }

  function addMessage(m) {
    // the "delivered" event may arrive over SSE before the POST's answer (free agent): the delivery is not lost
    if (m.delivered) state.delivered.add(m.id);
    else if (state.delivered.has(m.id)) m = { ...m, delivered: true };
    if (state.seen.has(m.id)) {
      // the same message, new state (e.g. delivered): we redraw it in place
      const fresh = messageNode(m);
      if (m.kind !== "event") paths.link(fresh);
      thread.querySelector(`[data-id="${m.id}"]`)?.replaceWith(fresh);
      return;
    }
    state.seen.add(m.id);
    thread.querySelector(".empty")?.remove();
    const node = messageNode(m);
    if (m.kind !== "event") paths.link(node); // the paths in the message: click = Show in Finder
    const live = thread.querySelector(".live");
    if (live) thread.insertBefore(node, live); // the live block stays last
    else thread.append(node);
    scrollDown();
  }

  // eventNode: the team's notifications (approvals, reports, send-backs) enter the chat only as a short row;
  // the full report is on the task (Conversation). The T-N in the row opens the task.
  function eventNode(m) {
    const text = m.text || "";
    let head = text;
    const long = text.length > 160 || text.includes("\n");
    if (long) {
      const i = text.indexOf(": ");
      head = i > 0 && i <= 200 ? text.slice(0, i) : text.split("\n")[0].slice(0, 140).trimEnd() + "…";
    }
    const parts = [];
    let last = 0;
    for (const mt of head.matchAll(/\bT-(\d+)\b/g)) {
      parts.push(head.slice(last, mt.index));
      const t = (state.project.tasks || []).find((x) => x.number === Number(mt[1]));
      parts.push(t ? el("a", { class: "event-task", href: `#/p/${projectId}/tasks/${t.id}` }, mt[0]) : mt[0]);
      last = mt.index + mt[0].length;
    }
    parts.push(head.slice(last));
    return el("div", { class: "event", "data-id": m.id, title: long ? "The full text is on the task" : null }, parts);
  }

  function messageNode(m) {
    if (m.kind === "event") return eventNode(m);
    const mine = m.author === "user";
    return el("div", { class: "msg" + (mine ? " me" : ""), "data-id": m.id },
      el("span", { class: "msg-meta" }, `${mine ? "You" : m.author} · ${clock(m.createdAt)}`),
      m.text ? messageBody(m.text, mine) : null,
      m.attachments && m.attachments.length > 0 && el("div", { class: "attachments" }, m.attachments.map(attachmentNode)),
      mine && !m.delivered && el("span", { class: "pending" }, "queued"));
  }

  // messageBody: agents' messages come in markdown; the user's stay plain text (only ``` becomes code).
  // A long user message (pasted code) and the agents' long code blocks are shown collapsed.
  function messageBody(text, mine) {
    const lines = text.split("\n").length;
    if (mine) {
      const bubble = el("div", { class: "bubble" }, userText(text));
      const long = lines > USER_LINES + 2 || text.length > 1200;
      return long ? collapsible(bubble, USER_LINES, lines) : bubble;
    }
    const bubble = el("div", { class: "bubble md-bubble" }, renderMarkdown(text));
    for (const pre of bubble.querySelectorAll(".md-pre")) {
      const n = pre.textContent.split("\n").length;
      if (n > CODE_LINES + 4) {
        const at = pre.nextSibling, parent = pre.parentNode;
        parent.insertBefore(collapsible(pre, CODE_LINES, n), at);
      }
    }
    return bubble;
  }

  // scrollDown: scrolls to the end if the user was at the bottom before the new message (stickBottom, from the last scroll).
  // Measured after appending, a long answer would look "far from the bottom" and the chat would no longer scroll down.
  function scrollDown(force) {
    if (force || stickBottom) {
      thread.scrollTop = thread.scrollHeight;
      stickBottom = true;
    }
  }

  // sendText: a ready-written message (the quick actions); the input field stays as it was
  async function sendText(text) {
    if (!state.selected || sending) return;
    const agentId = state.selected;
    sending = true;
    try {
      const m = await api(`/api/agents/${agentId}/messages`, { method: "POST", body: { text } });
      if (state.selected === agentId) { addMessage(m); scrollDown(true); }
    } catch (err) {
      toast(err.message);
    } finally {
      sending = false;
    }
  }

  // giveTask: the task form on the board, with the agent already chosen
  function giveTask(agentId) {
    const open = () => {
      if (boardPanel !== "task") toggleTaskForm();
      const sel = editorSlot.querySelector("select");
      if (sel && [...sel.options].some((o) => o.value === String(agentId))) sel.value = String(agentId);
      editorSlot.querySelector("input")?.focus();
    };
    if (state.tab === "tasks") { open(); return; }
    window.addEventListener("hashchange", open, { once: true });
    location.hash = `#/p/${projectId}/tasks`;
  }

  async function send(e) {
    e.preventDefault();
    const text = input.value.trim();
    if ((!text && !state.pending.length) || !state.selected || sending) return;
    const agentId = state.selected; // the agent we send for, remembered while the request lasts
    sending = true;
    sendBtn.disabled = true;
    try {
      let m;
      const path = `/api/agents/${agentId}/messages`;
      if (state.pending.length) {
        const fd = new FormData();
        fd.append("text", text);
        for (const f of state.pending) fd.append("files", f, f.name);
        m = await upload(path, fd);
      } else {
        m = await api(path, { method: "POST", body: { text } });
      }
      // if the user switched the agent in the meantime, we do not touch the other agent's chat and list
      if (state.selected === agentId) {
        input.value = "";
        grow();
        clearPending();
        addMessage(m);
        scrollDown(true);
      }
    } catch (err) {
      toast(err.message);
    } finally {
      sending = false;
      sendBtn.disabled = false;
    }
  }

  // ---------- attachments in chat ----------
  function addPending(fileList) {
    state.pending.push(...Array.from(fileList));
    renderChips();
  }

  function clearPending() {
    state.pending.forEach(releaseThumb);
    state.pending = [];
    renderChips();
  }

  function renderChips() {
    chips.replaceChildren(...state.pending.map((f, i) =>
      el("span", { class: "chip" }, fileThumb(f), f.name,
        el("button", {
          type: "button", "aria-label": `Remove ${f.name}`,
          onclick: () => { releaseThumb(f); state.pending.splice(i, 1); renderChips(); },
        }, "\u00d7"))));
  }

  // attachmentNode: an image (thumbnail) or a link, plus Open / Show in Finder (the file is on this machine)
  function attachmentNode(a) {
    const url = `/api/files/${a.id}`;
    // a picture opens in a modal (with arrows between the chat's pictures), not in another tab
    const item = a.mime && a.mime.startsWith("image/")
      ? el("a", { href: url, title: a.name, onclick: (e) => { e.preventDefault(); showImage(a.id); } },
        el("img", { src: url, alt: a.name, loading: "lazy", "data-file": a.id, "data-name": a.name }))
      : el("a", { class: "file-link", href: url, target: "_blank", rel: "noopener" }, a.name);
    return el("div", { class: "attachment" }, item,
      el("div", { class: "attachment-actions" }, ...openButtons(url, a.name, "link-btn")));
  }

  // showImage: the modal with the open chat's pictures, starting from the one pressed
  function showImage(id) {
    const list = [...thread.querySelectorAll("img[data-file]")].map((img) => ({
      src: `/api/files/${img.dataset.file}`, name: img.dataset.name, base: `/api/files/${img.dataset.file}`, id: img.dataset.file }));
    openImage(list, Math.max(0, list.findIndex((x) => x.id === String(id))));
  }

  // ---------- project files ----------
  function fmtSize(n) {
    if (n < 1024) return `${n} B`;
    if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
    return `${(n / 1024 / 1024).toFixed(1)} MB`;
  }

  async function loadFiles() {
    let files;
    try {
      files = await api(`/api/projects/${projectId}/files`);
    } catch (err) {
      toast(err.message);
      return;
    }
    if (gone()) return;
    if (!files.length) {
      filesList.replaceChildren(el("p", { class: "hint" }, "No files. Drag files here or click Upload."));
      return;
    }
    filesList.replaceChildren(...files.map((f) =>
      el("div", { class: "file-row" },
        el("a", { href: `/api/files/${f.id}`, target: "_blank", rel: "noopener" }, f.name),
        el("span", { class: "hint" }, fmtSize(f.size)),
        el("button", {
          type: "button", class: "btn small", "aria-label": `Delete ${f.name}`,
          onclick: () => removeFile(f),
        }, "x"))));
  }

  async function uploadProjectFiles(fileList) {
    const list = Array.from(fileList);
    if (!list.length) return;
    const fd = new FormData();
    for (const f of list) fd.append("files", f, f.name);
    try {
      await upload(`/api/projects/${projectId}/files`, fd);
    } catch (err) {
      toast(err.message);
    }
    await loadFiles();
  }

  async function removeFile(f) {
    if (!confirm(`Delete file ${f.name}?`)) return;
    try {
      await api(`/api/files/${f.id}`, { method: "DELETE" });
    } catch (err) {
      toast(err.message);
    }
    await loadFiles();
  }

  // drag & drop: dragover with preventDefault, otherwise the browser does not accept the drop
  function setupDrop(node, onFiles) {
    let depth = 0; // dragenter/dragleave also fire on children
    dropResets.push(() => { depth = 0; node.classList.remove("dropping"); });
    node.addEventListener("dragenter", (e) => { if (hasFiles(e)) { depth++; node.classList.add("dropping"); } });
    node.addEventListener("dragover", (e) => { if (hasFiles(e)) e.preventDefault(); });
    node.addEventListener("dragleave", () => { if (--depth <= 0) { depth = 0; node.classList.remove("dropping"); } });
    node.addEventListener("drop", (e) => {
      if (!hasFiles(e)) return;
      e.preventDefault();
      depth = 0;
      node.classList.remove("dropping");
      onFiles(e.dataTransfer.files);
    });
  }

  // window-level guard: a file dropped beside the zones would navigate the browser
  const guardOver = (e) => { if (hasFiles(e)) e.preventDefault(); };
  const guardDrop = (e) => {
    if (hasFiles(e)) e.preventDefault();
    dropResets.forEach((fn) => fn());
  };
  const guardEnd = () => dropResets.forEach((fn) => fn());
  window.addEventListener("dragover", guardOver);
  window.addEventListener("drop", guardDrop);
  window.addEventListener("dragend", guardEnd);

  // ---------- the selected agent's live run ----------
  function syncLive() {
    if (gone()) return;
    const a = selectedAgent();
    const runId = a?.activeRunId || null;
    if (runId === state.liveRunId) return;
    if (runId && runId === state.doneRunId) return; // run finished, activeRunId is still stale
    stopLive();
    if (!runId) return;
    state.liveRunId = runId;
    // Stop stops only this agent's run (the team goes on); on a task, the task waits for Resume
    const label = el("span", {}, `${a.name} is working now`);
    const stopBtn = el("button", {
      type: "button", class: "btn small live-stop", title: `Stop ${a.name} (the team keeps working)`,
      onclick: async () => {
        stopBtn.disabled = true;
        try {
          await api(`/api/agents/${a.id}/stop`, { method: "POST" });
        } catch (err) {
          stopBtn.disabled = false;
          toast(err.message);
        }
      },
    }, "Stop");
    const head = el("div", { class: "live-head" }, label, stopBtn);
    const box = el("div", { class: "live" }, head);
    thread.append(box);
    scrollDown();
    const render = liveRenderer(box);
    const es = new EventSource(`/api/runs/${runId}/events`);
    state.liveStream = es;
    es.onmessage = (msg) => {
      let ev;
      try { ev = JSON.parse(msg.data); } catch { return; }
      if (ev.type === "app_done") {
        state.doneRunId = runId;
        stopLive(); // the final answer comes as a normal message in the thread
        return;
      }
      render(ev);
      // the block's head shows the last tool used ("Forge is working · Edit CLAUDE.md")
      const tool = ev.type === "assistant" ? (ev.message?.content || []).filter((b) => b.type === "tool_use").pop() : null;
      if (tool) label.textContent = `${a.name} is working \u00b7 ${toolLabel(tool)}`;
      scrollDown();
    };
    es.onerror = () => {
      if (es.readyState === EventSource.CLOSED) stopLive();
    };
  }

  function stopLive() {
    state.liveStream?.close();
    state.liveStream = null;
    state.liveRunId = null;
    thread.querySelector(".live")?.remove();
  }

  // ---------- actions ----------
  async function projectAction(what) {
    try {
      await api(`/api/projects/${projectId}/${what}`, { method: "POST" });
      await reload();
    } catch (err) {
      toast(err.message);
    }
  }

  // taskAction: accept / unblock / nudge on a task. Returns true if it succeeded.
  async function taskAction(t, what) {
    try {
      await api(`/api/tasks/${t.id}/${what}`, { method: "POST" });
      await reload();
      return true;
    } catch (err) {
      toast(err.message);
      return false;
    }
  }

  // ---------- live sync with the server ----------
  let reloadTimer;
  async function reload() {
    try {
      state.project = await api(`/api/projects/${projectId}`);
    } catch (err) {
      toast(err.message);
      return;
    }
    if (gone()) return;
    if (!selectedAgent()) { state.selected = firstRootId(); syncHash(); } // agent deleted
    renderAll();
    if (boardPanel === "recurring") recurring?.update(state.project); // the open form is not redrawn
    modal?.refresh(state.project); // the open modal reloads its task
    syncLive();
  }
  const scheduleReload = () => {
    clearTimeout(reloadTimer);
    reloadTimer = setTimeout(reload, 150);
  };

  renderAll();
  syncModal(route.taskId); // refresh on a task's address: the modal reopens
  syncHistory(route.recurringId);
  loadFiles();
  await loadThread();
  syncLive();

  // the project's stream opens only now: until here there was nothing to close
  syncHash();
  if (gone()) {
    stopLive();
    modal?.destroy();
    closeImage();
    runHistory?.destroy();
    brainstorm.destroy();
    memory.destroy();
    map.destroy();
    window.removeEventListener("dragover", guardOver);
    window.removeEventListener("drop", guardDrop);
    window.removeEventListener("dragend", guardEnd);
    document.removeEventListener("pointerdown", closeMenus);
    document.removeEventListener("keydown", onShortcut);
    if (teamOutside) document.removeEventListener("click", teamOutside);
    explorer?.close();
    return () => {};
  }
  // The project's stream. The server sends a ping every 15 s; if nothing comes for 45 s (a connection dead in silence:
  // sleep, frozen tab, changed network) we reopen it and reload everything, otherwise the chat stays with "queued".
  const STALE_MS = 45000;
  let events = null;
  let hadError = false;
  let lastEvent = Date.now();
  // resync: after a reconnect we may have lost events, we reload everything
  async function resync() {
    await reload();
    loadFiles();
    brainstorm.refresh(0);
    await loadThread();
    syncLive();
  }
  function connect() {
    events?.close();
    lastEvent = Date.now();
    events = new EventSource(`/api/projects/${projectId}/events`);
    events.onmessage = (msg) => {
      lastEvent = Date.now();
      let ev;
      try { ev = JSON.parse(msg.data); } catch { return; }
      if (ev.type === "ping") return;
      if (ev.type === "message" && ev.data.agentId === state.selected) addMessage(ev.data);
      if (ev.type === "files") loadFiles();
      // Brainstorm: the open topic reloads, for the others only the list (badge); it does not touch the rest of the page
      if (ev.type === "brainstorm") { brainstorm.refresh(ev.data?.topicId || 0); return; }
      if (ev.type === "memory") { memory.refresh(); return; }
      if (ev.type === "map") { map.refresh(); return; }
      // an MCP server was connected / disconnected: its sign-in cards in Needs you close or come back
      if (ev.type === "mcp_auth") { scheduleReload(); return; }
      // Run history: only on task changes (a new run, a status, attached files), not on every message
      if (ev.type === "task") runHistory?.refresh();
      scheduleReload();
    };
    events.onerror = () => { hadError = true; };
    events.onopen = () => {
      lastEvent = Date.now();
      // after a reconnect (e.g. server restart, subscriber removed by the server) we reload everything
      if (!hadError) return;
      hadError = false;
      resync();
    };
  }
  // checkStream: a stream silent for too long = dead; we reopen it (onopen does the resync)
  function checkStream() {
    if (disposed || Date.now() - lastEvent < STALE_MS) return;
    hadError = true;
    connect();
  }
  connect();
  const streamTimer = setInterval(checkStream, 10000);
  // timers run rarely in hidden tabs: we also check when the tab comes back to the front / the network returns
  const onVisible = () => { if (document.visibilityState === "visible") checkStream(); };
  document.addEventListener("visibilitychange", onVisible);
  window.addEventListener("online", checkStream);

  const cleanup = () => {
    disposed = true;
    editor?.destroy();
    modal?.destroy();
    runHistory?.destroy();
    brainstorm.destroy();
    memory.destroy();
    map.destroy();
    window.removeEventListener("dragover", guardOver);
    window.removeEventListener("drop", guardDrop);
    window.removeEventListener("dragend", guardEnd);
    events.close();
    clearInterval(streamTimer);
    document.removeEventListener("visibilitychange", onVisible);
    window.removeEventListener("online", checkStream);
    document.removeEventListener("pointerdown", closeMenus);
    document.removeEventListener("keydown", onShortcut);
    if (teamOutside) document.removeEventListener("click", teamOutside);
    explorer?.close();
    canvas.destroy();
    stopLive();
    clearTimeout(reloadTimer);
    clearInterval(agesTimer);
  };
  if (state.tab === "stats") stats.load(); // page opened directly on #/p/3/stats
  if (state.tab === "brainstorm") brainstorm.open(route.topicId); // or directly on #/p/3/brainstorm/4
  else brainstorm.refresh(0); // only for the badge
  if (state.tab === "memory") memory.enter(route.memoryId); // or directly on #/p/3/memory/5
  if (state.tab === "map") map.enter(route.mapKey); // or directly on #/p/3/map/overview
  return { cleanup, update };
}

// toolLabel: "editing CLAUDE.md", "running npm test", "reading app.js" (the live block's head)
function toolLabel(block) {
  const i = block.input || {};
  const file = (i.file_path || "").split("/").pop();
  switch (block.name) {
    case "Edit": case "MultiEdit": case "Write": return `editing ${file}`;
    case "Read": return `reading ${file}`;
    case "Bash": return `running ${String(i.command || "").split("\n")[0].slice(0, 60)}`;
    case "Grep": case "Glob": return `searching ${i.pattern || ""}`.trim();
    case "WebSearch": case "WebFetch": return "on the web";
    default: return block.name.replace(/^mcp__team__/, "").replaceAll("_", " ");
  }
}

// homePath: the user's home folder as "~" (/Users/ana/x, /home/ana/x, C:\Users\ana\x -> ~/x), to keep the paths short
function homePath(p) {
  return String(p || "").replace(/^(\/Users\/[^/]+|\/home\/[^/]+|[A-Za-z]:\\Users\\[^\\]+)(?=$|[\\/])/, "~");
}
