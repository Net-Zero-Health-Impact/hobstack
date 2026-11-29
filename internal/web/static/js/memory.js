// The Memory tab of a project: the decisions and facts the agents see in every turn.
// Agents write them through MCP (remember / forget); here the user adds, edits, locks and deletes them.
// Layout: a table of entries on the left, an inspector with the selected entry on the right
// (on narrow screens the inspector slides in over the page).
// Spec: docs/superpowers/specs/2026-11-27-hobstack-project-memory-design.md
import { api } from "./api.js";
import { el, avatar, toast, toneOf } from "./ui.js";
import { renderMarkdown } from "./md.js";

const fold = (s) => String(s || "").normalize("NFD").replace(/[̀-ͯ]/g, "").toLowerCase();

// ago: "5 min ago" (long, in the inspector); short: "5 min" (the table's When column)
function ago(iso, short = false) {
  if (!iso) return "";
  const d = new Date(iso);
  const mins = Math.max(0, (Date.now() - d.getTime()) / 60000);
  const tail = short ? "" : " ago";
  if (mins < 1) return "just now";
  if (mins < 60) return `${Math.floor(mins)} min${tail}`;
  if (mins < 60 * 24) return `${Math.floor(mins / 60)} h${tail}`;
  if (mins < 60 * 48) return "yesterday";
  return d.toLocaleDateString("en-GB", { month: "short", day: "numeric" });
}

const fullDate = (iso) => new Date(iso).toLocaleString("en-GB", { day: "numeric", month: "short", year: "numeric", hour: "2-digit", minute: "2-digit" });

const ACTIONS = { set: "saved", forget: "deleted", restore: "restored", lock: "locked", unlock: "unlocked" };

// the key's area: "lessons.forge.clean-index" -> "lessons"
const areaOf = (key) => String(key || "").split(".")[0];

// memoryView(projectId): { el, enter(id), refresh, destroy }
export function memoryView(projectId) {
  const state = {
    list: [], deleted: [], loaded: false, query: "", area: "", showDeleted: false,
    selectedId: null, // the entry in the inspector
    mode: "view", // view | edit | add
    history: null, // the selected entry's history (null = loading)
  };

  const search = el("input", {
    type: "search", placeholder: "Search", "aria-label": "Search memory",
    oninput: () => { state.query = search.value; paintTable(); },
    onkeydown: (e) => { if (e.key === "Escape" && search.value) { search.value = ""; state.query = ""; paintTable(); e.stopPropagation(); } },
  });
  const areaSelect = el("select", {
    class: "mem-area", "aria-label": "Filter by key",
    onchange: () => { state.area = areaSelect.value; paintTable(); },
  });
  const deletedBtn = el("button", { type: "button", class: "btn ghost", onclick: () => toggleDeleted() });
  const addBtn = el("button", { type: "button", class: "btn primary", onclick: () => openAdd() }, "+ Add");
  // the warning when the turn's index is full (inIndex comes from the server, same limits as prompt.MemoryIndex)
  const fullNote = el("div", { class: "mem-full", role: "status" });
  const tbody = el("tbody");
  const table = el("table", { class: "mem-table" },
    el("thead", {}, el("tr", {},
      el("th", { class: "c-key" }, "Key"), el("th", { class: "c-fact" }, "Fact"), el("th", { class: "c-agent" }, "Agent"),
      el("th", { class: "c-task" }, "Task"), el("th", { class: "c-when" }, "When"))),
    tbody);
  const tableBox = el("div", { class: "mem-table-box" }, table);
  const inspector = el("aside", { class: "mem-inspector", "aria-label": "Memory entry" });
  const titleEl = el("h1", { class: "mem-title" }, "Project memory");
  const root = el("section", {
    class: "tab-body memory-body",
    onkeydown: (e) => onKey(e),
  },
  el("div", { class: "mem-toolbar" },
    titleEl,
    el("label", { class: "mem-search" }, searchIcon(), search),
    el("label", { class: "mem-area-label" }, el("span", {}, "Key"), areaSelect),
    el("span", { class: "grow" }), deletedBtn, addBtn),
  fullNote,
  el("div", { class: "mem-layout" }, tableBox, inspector));

  function searchIcon() {
    const s = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    s.setAttribute("viewBox", "0 0 16 16");
    s.setAttribute("aria-hidden", "true");
    s.innerHTML = '<circle cx="7" cy="7" r="4.5" fill="none" stroke="currentColor" stroke-width="1.6"/><path d="M10.5 10.5 14 14" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/>';
    return s;
  }

  async function load() {
    try {
      const [list, deleted] = await Promise.all([
        api(`/api/projects/${projectId}/memory`),
        api(`/api/projects/${projectId}/memory?deleted=1`),
      ]);
      state.list = list || [];
      state.deleted = deleted || [];
      state.loaded = true;
    } catch (err) {
      toast(err.message);
      return;
    }
    paintTable();
    // while editing / adding the form is not redrawn (the typed text would be lost)
    if (state.mode === "view") paintInspector();
  }

  // fill: replaceChildren with el()'s rules (nested arrays are flattened, null / false are skipped)
  function fill(node, ...kids) {
    node.replaceChildren(...kids.flat(Infinity).filter((k) => k != null && k !== false));
  }

  function find(id) {
    return state.list.find((m) => m.id === id) || state.deleted.find((m) => m.id === id);
  }

  // ---------- table ----------
  function source() { return state.showDeleted ? state.deleted : state.list; }

  function visible() {
    const q = fold(state.query).trim();
    const words = q ? q.split(/\s+/) : [];
    return source().filter((m) => {
      if (state.area && areaOf(m.key) !== state.area) return false;
      const hay = fold(`${m.key} ${m.summary} ${m.body}`);
      return words.every((w) => hay.includes(w));
    });
  }

  function paintAreas() {
    const counts = new Map();
    for (const m of source()) counts.set(areaOf(m.key), (counts.get(areaOf(m.key)) || 0) + 1);
    if (state.area && !counts.has(state.area)) state.area = "";
    const areas = [...counts].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));
    fill(areaSelect, 
      el("option", { value: "" }, `All keys (${source().length})`),
      areas.map(([a, n]) => el("option", { value: a }, `${a}.* (${n})`)));
    areaSelect.value = state.area;
    areaSelect.classList.toggle("on", !!state.area);
  }

  function agentCell(m) {
    if (!m.authorAgentId) return el("span", { class: "mem-agent" }, el("span", { class: "mem-dot you" }), "You");
    const [tone] = toneOf(m.authorName, "worker");
    return el("span", { class: "mem-agent" }, el("span", { class: "mem-dot", style: `--tone:${tone}` }), m.authorName);
  }

  // the small marks next to the key: locked, expiry, left out of the turn
  function marks(m) {
    const out = [];
    if (m.locked) out.push(el("span", { class: "mem-mark lock", title: "Locked: agents cannot change it" }, "Locked"));
    const exp = expiry(m);
    if (exp) out.push(exp);
    if (!m.deletedAt && m.inIndex === false) {
      out.push(el("span", { class: "mem-mark out", title: "Not listed in the agents' turn: they find it only by searching" }, "Not in turn"));
    }
    return out;
  }

  // expiry: "expires in 5d" / "expires today"; nothing for permanent, locked or deleted entries
  function expiry(m) {
    if (!m.expiresAt || m.locked || m.deletedAt) return null;
    const days = (new Date(m.expiresAt) - Date.now()) / 86400000;
    return el("span", { class: "mem-mark", title: `Deleted automatically on ${fullDate(m.expiresAt)}` },
      days < 1 ? "expires today" : `expires in ${Math.round(days)}d`);
  }

  function row(m) {
    const when = m.deletedAt || m.updatedAt;
    return el("tr", {
      class: "mem-row" + (m.id === state.selectedId ? " selected" : "") + (m.deletedAt ? " deleted" : ""),
      tabindex: "0", "data-id": m.id, "aria-selected": m.id === state.selectedId ? "true" : "false",
      onclick: () => select(m.id),
    },
    el("td", { class: "c-key" }, el("div", { class: "mem-key-cell" }, el("code", { class: "mem-key" }, m.key), marks(m))),
    el("td", { class: "c-fact" }, el("div", { class: "mem-fact", title: m.summary }, m.summary)),
    el("td", { class: "c-agent" }, agentCell(m)),
    el("td", { class: "c-task" }, m.taskRef ? el("a", {
      class: "mem-task", href: `#/p/${projectId}/tasks/${m.taskId}`, title: "Open the task",
      onclick: (e) => e.stopPropagation(),
    }, m.taskRef) : el("span", { class: "dim" }, "–")),
    el("td", { class: "c-when", title: (m.deletedAt ? "Deleted " : "Updated ") + fullDate(when) }, ago(when, true)));
  }

  function paintTable() {
    titleEl.textContent = state.showDeleted ? "Deleted memory" : "Project memory";
    deletedBtn.textContent = state.showDeleted ? "Back to memory" : `Deleted (${state.deleted.length})`;
    deletedBtn.hidden = !state.showDeleted && state.deleted.length === 0;
    addBtn.hidden = state.showDeleted;
    paintFull();
    paintAreas();
    if (!state.loaded) { tbody.replaceChildren(emptyRow("Loading…")); return; }
    const src = source();
    if (!src.length) {
      tbody.replaceChildren(state.showDeleted ? emptyRow("No deleted entries.") : el("tr", {}, el("td", { colspan: "5" },
        el("div", { class: "empty-state mem-empty" },
          el("h2", {}, "No memory yet"),
          el("p", {}, "When an agent learns a rule (from a send-back, your decision or an architecture choice) it saves it here, and every agent sees it from then on."),
          el("button", { type: "button", class: "btn primary", onclick: () => openAdd() }, "+ Add the first entry")))));
      return;
    }
    const shown = visible();
    tbody.replaceChildren(...(shown.length ? shown.map(row) : [emptyRow("Nothing matches your search.")]));
  }

  function emptyRow(text) {
    return el("tr", {}, el("td", { colspan: "5", class: "mem-none" }, text));
  }

  function paintFull() {
    const out = state.list.filter((m) => m.inIndex === false).length;
    fullNote.hidden = state.showDeleted || !out;
    if (fullNote.hidden) return;
    fullNote.replaceChildren(
      el("strong", {}, "The memory index is full. "),
      `${out} of ${state.list.length} entries don't fit in the list agents get in each turn (max 40 lines, 3000 characters); agents find them only by searching. ` +
      "Delete outdated entries, shorten long summaries, or lock the ones every agent must see (locked entries come first).");
  }

  function toggleDeleted() {
    state.showDeleted = !state.showDeleted;
    state.area = "";
    select(null);
    paintTable();
  }

  // ---------- selection ----------
  function setHash(id) {
    const want = id ? `#/p/${projectId}/memory/${id}` : `#/p/${projectId}/memory`;
    if (location.hash !== want) history.replaceState(null, "", want);
  }

  function select(id) {
    if (id != null && !state.loaded) { load().then(() => select(id)); return; }
    if (id != null && !find(id)) {
      setHash(null);
      toast("Memory entry not found");
      id = null;
    }
    const m = id != null ? find(id) : null;
    // an entry from the other list (deleted / active) switches the view
    if (m && !!m.deletedAt !== state.showDeleted) { state.showDeleted = !!m.deletedAt; state.area = ""; }
    // the selected entry stays visible: a key filter or a search that hides it is cleared
    if (m && !visible().includes(m)) { state.area = ""; state.query = ""; search.value = ""; }
    const changed = state.selectedId !== id;
    state.selectedId = id;
    state.mode = "view";
    if (changed) state.history = null;
    setHash(id);
    paintTable();
    paintInspector();
    if (id != null && changed) loadHistory(id);
    if (id == null) return;
    if (stacked()) revealInspector();
    else tbody.querySelector(".mem-row.selected")?.scrollIntoView({ block: "nearest" });
  }

  // stacked: on narrow pages the inspector sits above the table (see app.css), not beside it
  function stacked() {
    return inspector.getBoundingClientRect().top < tableBox.getBoundingClientRect().top;
  }

  function revealInspector() {
    if (stacked()) inspector.scrollIntoView({ block: "start" }); // scroll-margin-top keeps it under the top bar
  }

  async function loadHistory(id) {
    try {
      const h = await api(`/api/memory/${id}/history`);
      if (state.selectedId === id) { state.history = h; if (state.mode === "view") paintInspector(); }
    } catch {}
  }

  // keys: Up / Down move through the table, Esc cancels editing or closes the inspector
  function onKey(e) {
    if (e.target.closest?.(".ps-overlay")) return; // the switcher (Cmd+K) has its own keys
    const typing = /^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName);
    if (e.key === "Escape") {
      if (state.mode !== "view") { e.preventDefault(); state.mode = "view"; paintInspector(); return; }
      if (state.selectedId != null && !typing) { e.preventDefault(); select(null); }
      return;
    }
    if ((e.key === "ArrowDown" || e.key === "ArrowUp") && !typing && e.target.closest?.(".mem-table")) {
      e.preventDefault();
      const ids = visible().map((m) => m.id);
      if (!ids.length) return;
      const i = ids.indexOf(state.selectedId);
      const next = i < 0 ? 0 : Math.min(ids.length - 1, Math.max(0, i + (e.key === "ArrowDown" ? 1 : -1)));
      select(ids[next]);
      tbody.querySelector(".mem-row.selected")?.focus();
    }
  }

  // ---------- inspector ----------
  function closeBtn() {
    return el("button", { type: "button", class: "drawer-close mem-close", "aria-label": "Close", onclick: () => select(null) }, "×");
  }

  function fact(label, value) {
    return [el("dt", {}, label), el("dd", {}, value)];
  }

  function paintInspector() {
    inspector.classList.toggle("open", state.selectedId != null || state.mode === "add");
    if (state.mode === "add") return; // the add form is drawn once by openAdd
    const m = state.selectedId != null ? find(state.selectedId) : null;
    if (!m) {
      state.selectedId = null;
      fill(inspector, el("div", { class: "mem-placeholder" },
        el("h3", {}, "What agents remember"),
        el("p", {}, "Decisions and facts every agent of this project sees in each turn. Agents add them as they work; you can add, edit, lock or delete them here."),
        el("p", { class: "hint" }, "Select an entry to see its details and history.")));
      return;
    }
    if (state.mode === "edit") { paintEdit(m); return; }

    const visibleText = m.deletedAt ? "nobody (deleted)"
      : m.inIndex === false ? "only when an agent searches (the index is full)"
        : m.locked ? "all agents, in every turn (listed first)" : "all agents, in every turn";
    const by = m.authorAgentId
      ? el("span", { class: "mem-by" }, avatar(m.authorName, "worker", 22), m.authorName)
      : el("span", { class: "mem-by" }, el("span", { class: "mem-you" }, "You"));
    const actions = m.deletedAt
      ? [el("button", { type: "button", class: "btn", onclick: () => restoreEntry(m) }, "Restore")]
      : [
        el("button", { type: "button", class: "btn", onclick: () => { state.mode = "edit"; paintInspector(); } }, "Edit"),
        el("button", { type: "button", class: "btn", onclick: () => lockEntry(m, !m.locked) }, m.locked ? "Unlock" : "Lock"),
        el("span", { class: "grow" }),
        el("button", { type: "button", class: "btn mem-delete", onclick: () => deleteEntry(m) }, "Delete"),
      ];
    const hist = state.history;
    fill(inspector, 
      el("div", { class: "mem-ins-head" },
        el("code", { class: "mem-key big" }, m.key),
        m.deletedAt ? el("span", { class: "mem-mark del" }, "Deleted") : null,
        el("span", { class: "grow" }), closeBtn()),
      el("p", { class: "mem-ins-summary" }, m.summary),
      m.body ? el("div", { class: "md mem-body" }, renderMarkdown(m.body)) : null,
      el("dl", { class: "mem-facts" },
        fact("Added by", by),
        fact("Task", m.taskRef ? el("a", { class: "mem-task", href: `#/p/${projectId}/tasks/${m.taskId}` }, m.taskRef) : el("span", { class: "dim" }, "–")),
        fact("When", el("span", { title: fullDate(m.updatedAt) }, ago(m.updatedAt))),
        m.deletedAt ? fact("Deleted", el("span", { title: fullDate(m.deletedAt) }, ago(m.deletedAt))) : null,
        fact("Visible", visibleText),
        m.locked ? fact("Locked", "agents cannot change or delete it; they tell you if they think it is wrong") : null,
        !m.locked && !m.deletedAt && m.expiresAt ? fact("Expires", el("span", { title: fullDate(m.expiresAt) }, expiry(m)?.textContent || "")) : null),
      el("div", { class: "mem-ins-actions" }, actions),
      el("div", { class: "mem-history" },
        el("h4", {}, "History"),
        hist == null ? el("p", { class: "hint" }, "Loading…") : el("ol", {}, hist.map((v) => el("li", {},
          el("span", { class: "mem-h-who" }, `${v.authorName} ${ACTIONS[v.action] || v.action}`),
          el("span", { class: "hint" }, ` · ${new Date(v.at).toLocaleString("en-GB", { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" })}`),
          v.reason ? el("div", { class: "mem-h-reason" }, `Reason: ${v.reason}`) : null,
          v.action === "set" ? el("div", { class: "mem-h-text" }, v.summary) : null)))));
  }

  function paintEdit(m) {
    const summary = el("input", { type: "text", maxlength: "140", value: m.summary, "aria-label": "Summary" });
    const body = el("textarea", { rows: "8", maxlength: "4000", "aria-label": "Details" }, m.body);
    // after how long it deletes itself; a value set by an agent (e.g. 14 days) stays in the list
    const ttlChoices = [[0, "Never"], [1, "1 day"], [7, "7 days"], [30, "30 days"], [90, "90 days"]];
    if (m.ttlDays && !ttlChoices.some(([d]) => d === m.ttlDays)) ttlChoices.push([m.ttlDays, `${m.ttlDays} days`]);
    ttlChoices.sort((a, b) => a[0] - b[0]);
    const ttl = el("select", { value: String(m.ttlDays || 0), "aria-label": "Expires after" },
      ttlChoices.map(([d, label]) => el("option", { value: String(d) }, label)));
    fill(inspector, 
      el("div", { class: "mem-ins-head" }, el("code", { class: "mem-key big" }, m.key), el("span", { class: "grow" }), closeBtn()),
      el("form", {
        class: "mem-form", onsubmit: async (e) => {
          e.preventDefault();
          try {
            await api(`/api/memory/${m.id}`, { method: "PUT", body: { summary: summary.value, body: body.value, ttlDays: Number(ttl.value) } });
            state.mode = "view";
            state.history = null;
            await load();
            loadHistory(m.id);
          } catch (err) { toast(err.message); }
        },
      },
      el("label", {}, "Summary", summary, el("span", { class: "hint" }, "One line, the rule or fact itself (max 140 characters).")),
      el("label", {}, "Details", body),
      el("label", {}, "Expires after", ttl, el("span", { class: "hint" },
        m.locked ? "Locked entries never expire." : "The entry is deleted automatically after this long without changes.")),
      el("div", { class: "mem-ins-actions" },
        el("button", { type: "submit", class: "btn primary" }, "Save"),
        el("button", { type: "button", class: "btn ghost", onclick: () => { state.mode = "view"; paintInspector(); } }, "Cancel"))));
    setTimeout(() => summary.focus(), 0);
  }

  function openAdd() {
    if (state.showDeleted) { state.showDeleted = false; state.area = ""; }
    state.selectedId = null;
    state.mode = "add";
    setHash(null);
    paintTable();
    inspector.classList.add("open");
    revealInspector();
    const key = el("input", { type: "text", maxlength: "60", placeholder: "area.topic, for example ui.dates", "aria-label": "Key" });
    const summary = el("input", { type: "text", maxlength: "140", placeholder: "Show dates as DD.MM.YYYY everywhere", "aria-label": "Summary" });
    const body = el("textarea", { rows: "6", maxlength: "4000", placeholder: "Why, examples, exceptions (optional)", "aria-label": "Details" });
    const locked = el("input", { type: "checkbox" });
    const cancel = () => { state.mode = "view"; paintInspector(); };
    fill(inspector, 
      el("div", { class: "mem-ins-head" }, el("h3", {}, "Add to memory"), el("span", { class: "grow" }),
        el("button", { type: "button", class: "drawer-close mem-close", "aria-label": "Close", onclick: cancel }, "×")),
      el("form", {
        class: "mem-form", onsubmit: async (e) => {
          e.preventDefault();
          try {
            const m = await api(`/api/projects/${projectId}/memory`, {
              method: "POST", body: { key: key.value, summary: summary.value, body: body.value, locked: locked.checked },
            });
            state.mode = "view";
            await load();
            select(m.id);
            toast(`Saved ${m.key}`, "ok");
          } catch (err) { toast(err.message); }
        },
      },
      el("label", {}, "Key", key, el("span", { class: "hint" }, "Short and stable; agents update an entry by its key.")),
      el("label", {}, "Summary", summary, el("span", { class: "hint" }, "One line, shown to every agent in each turn.")),
      el("label", {}, "Details", body),
      el("label", { class: "mem-check" }, locked, "Lock it (agents cannot change or delete it)"),
      el("div", { class: "mem-ins-actions" },
        el("button", { type: "submit", class: "btn primary" }, "Save"),
        el("button", { type: "button", class: "btn ghost", onclick: cancel }, "Cancel"))));
    setTimeout(() => key.focus(), 0);
  }

  // ---------- actions ----------
  async function lockEntry(m, locked) {
    try {
      await api(`/api/memory/${m.id}/lock`, { method: "PUT", body: { locked } });
      await load();
      loadHistory(m.id);
    } catch (err) { toast(err.message); }
  }

  async function deleteEntry(m) {
    try {
      await api(`/api/memory/${m.id}`, { method: "DELETE" });
      // the inspector moves to the next row, so several entries can be cleaned up in a row
      const ids = visible().map((x) => x.id);
      const i = ids.indexOf(m.id);
      const next = ids[i + 1] ?? ids[i - 1] ?? null;
      await load();
      select(next != null && find(next) && !find(next).deletedAt ? next : null);
      toast(`Deleted ${m.key}`, "ok", { label: "Undo", onClick: () => restoreEntry(m) });
    } catch (err) { toast(err.message); }
  }

  async function restoreEntry(m) {
    try {
      await api(`/api/memory/${m.id}/restore`, { method: "POST" });
      await load();
      if (state.selectedId === m.id) { state.history = null; paintInspector(); loadHistory(m.id); }
    } catch (err) { toast(err.message); }
  }

  paintTable();
  paintInspector();
  return {
    el: root,
    // enter: the entry on the tab (the first time it loads the list); id = the entry from the address
    enter: (id) => {
      if (id) { if (state.selectedId !== id) select(id); return; }
      if (!state.loaded) load();
      else if (state.selectedId != null && state.mode === "view") select(null); // Back from the browser
    },
    refresh: () => { if (state.loaded) load(); },
    // leaving the tab: drop an unsaved form, keep the selection
    destroy: () => { if (state.mode !== "view") { state.mode = "view"; paintInspector(); } },
  };
}
