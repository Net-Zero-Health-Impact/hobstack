import { el, avatar, toast } from "./ui.js";
import { needsCount } from "./projects.js";
import { cachedProjects, projectsStale, loadProjects } from "./project-cache.js";
import { readRecent } from "./project-switcher.js";
import { omniRows, enterAction } from "./omnibox-logic.js";
import { isMac } from "./code-explorer.js";

// omnibox.js: the shared field in the middle of the top bar's second row. It searches the current project's tasks
// and the projects; with no match, Enter sends the text to the project's root lead (chat). Cmd/Ctrl+K focuses it
// from anywhere (app.js). The logic (rows, Enter) is in omnibox-logic.js; here only the DOM.
// While it has focus the top bar rises above the modals (body.omni-up), so it also works over the task modal / code explorer.

const KEEP_TABS = ["tasks", "team", "files", "stats"]; // the sections kept when switching project (as the old switcher)
const STATUS = { queued: "Queued", in_progress: "In progress", review: "Review", done: "Done", blocked: "Blocked" };

const boxes = new Set(); // the fields on the page (one per top bar)

// focusOmnibox: Cmd/Ctrl+K and the + button: the field of the top bar on screen (not the one of a page still being
// drawn hidden during a route change)
export function focusOmnibox() {
  for (const b of boxes) if (!b.isConnected) boxes.delete(b);
  const live = [...boxes].filter((b) => !b.closest(".view-pending"));
  const box = live[live.length - 1];
  if (!box) { document.querySelector(".topbar input.search")?.focus(); return; } // Projects: the table's search
  box.input.focus();
  box.input.select();
}

function placeholderText(ctx) {
  const root = ctx?.root?.();
  return root ? `Search, or tell ${root.name} what the team should do` : "Search projects";
}

function currentSection() {
  const m = (location.hash || "").match(/^#\/p\/\d+\/([\w-]+)/);
  return m && KEEP_TABS.includes(m[1]) ? m[1] : null;
}

// omnibox: one field. getCtx returns the project page's context, or null elsewhere; each field has its own, so a
// field never acts for another project's page:
// { projectId, tasks(): Task[], root(): {id, name} | null, onSend(agentId, text): Promise, onTask(id) }
export function omnibox(getCtx = () => null) {
  const input = el("input", {
    type: "text", class: "omni-input", autocomplete: "off", spellcheck: "false",
    role: "combobox", "aria-expanded": "false", "aria-autocomplete": "list", "aria-label": "Search or message the team lead",
  });
  const list = el("ul", { class: "omni-list", role: "listbox", hidden: true });
  const wrap = el("div", { class: "omni" },
    el("span", { class: "omni-icon", "aria-hidden": "true" }, "⌕"),
    input,
    el("kbd", { class: "omni-kbd", "aria-hidden": "true" }, isMac ? "⌘K" : "Ctrl K"),
    list);
  const id = "omni-" + Math.random().toString(36).slice(2, 8);
  list.id = id;
  input.setAttribute("aria-controls", id);

  let rows = [];
  let active = 0;
  let sending = false;

  wrap.input = input;
  wrap.refreshPlaceholder = () => { input.placeholder = placeholderText(getCtx()); };
  wrap.refreshPlaceholder();
  boxes.add(wrap);

  function projects() {
    const cached = cachedProjects();
    if (projectsStale()) loadProjects().then(() => { if (!list.hidden) recompute(); }).catch(() => { /* stays on the cached list */ });
    return cached || [];
  }

  function recompute() {
    const ctx = getCtx();
    const pid = ctx?.projectId ?? null;
    rows = omniRows({
      q: input.value,
      tasks: ctx?.tasks?.() || [],
      projects: projects(),
      recent: readRecent(),
      currentId: pid,
      root: ctx?.root?.() || null,
    });
    active = 0;
    paint();
  }

  function rowNode(r, i) {
    const ctx = getCtx();
    const on = i === active;
    const attrs = {
      id: `${id}-${i}`, role: "option", "aria-selected": String(on), class: `omni-row omni-${r.kind}` + (on ? " on" : ""),
      onmousemove: () => { if (active !== i) { active = i; paint(); } },
      onmousedown: (e) => e.preventDefault(), // keep the focus in the field
      onclick: (e) => run(i, e.metaKey || e.ctrlKey),
    };
    if (r.kind === "task") {
      const t = r.task;
      return el("li", attrs, el("span", { class: "omni-num" }, `T-${t.number}`),
        el("span", { class: "omni-name" }, t.title),
        el("span", { class: `omni-status s-${t.status}` }, STATUS[t.status] || t.status));
    }
    if (r.kind === "project") {
      const p = r.project;
      const needs = needsCount(p);
      return el("li", attrs, avatar(p.name, "worker", 22),
        el("span", { class: "omni-name" }, p.name),
        p.category ? el("span", { class: "omni-cat" }, p.category) : null,
        needs ? el("span", { class: "badge-needs-you" }, `${needs} ${needs === 1 ? "needs" : "need"} you`) : null,
        p.id === ctx?.projectId ? el("span", { class: "omni-here" }, "current") : null);
    }
    if (r.kind === "send") {
      return el("li", attrs, el("span", { class: "omni-enter", "aria-hidden": "true" }, "↵"),
        el("span", { class: "omni-name" }, `Send to ${r.root.name}: `, el("q", {}, r.text)));
    }
    return el("li", { class: "omni-row omni-none", role: "option", "aria-disabled": "true" }, "No matches");
  }

  function paint() {
    const nodes = [];
    let group = null;
    rows.forEach((r, i) => {
      const g = r.kind === "task" ? "Tasks" : r.kind === "project" ? (input.value.trim() ? "Projects" : "Recent projects") : null;
      if (g && g !== group) { nodes.push(el("li", { class: "omni-group", role: "presentation" }, g)); group = g; }
      nodes.push(rowNode(r, i));
    });
    list.replaceChildren(...nodes);
    if (rows[active] && rows[active].kind !== "none") input.setAttribute("aria-activedescendant", `${id}-${active}`);
    else input.removeAttribute("aria-activedescendant");
    list.querySelector(".omni-row.on")?.scrollIntoView({ block: "nearest" });
  }

  function open() {
    if (!list.hidden) return;
    list.hidden = false;
    input.setAttribute("aria-expanded", "true");
    recompute();
  }

  function close() {
    list.hidden = true;
    input.setAttribute("aria-expanded", "false");
  }

  async function run(i, newTab) {
    const ctx = getCtx();
    const action = enterAction(rows, i, { newTab });
    if (!action) return;
    if (action.type === "task") {
      close(); input.blur();
      ctx?.onTask?.(action.id);
    } else if (action.type === "project") {
      const href = `#/p/${action.id}` + (currentSection() ? "/" + currentSection() : "");
      close(); input.value = ""; input.blur();
      // in the app's own window (a single window) "new tab" stays in the same window
      if (action.newTab && !window.hobstackApp) window.open(location.pathname + location.search + href, "_blank");
      else location.hash = href;
    } else if (action.type === "send") {
      if (sending || !ctx?.onSend) return;
      sending = true;
      wrap.classList.add("busy");
      try {
        await ctx.onSend(action.agentId, action.text);
        input.value = "";
        close(); input.blur();
      } catch (err) {
        toast(err.message); // the text stays in the field
      } finally {
        sending = false;
        wrap.classList.remove("busy");
      }
    }
  }

  input.addEventListener("focus", () => {
    wrap.refreshPlaceholder();
    document.body.classList.add("omni-up");
    open();
  });
  input.addEventListener("blur", () => {
    document.body.classList.remove("omni-up");
    close();
  });
  input.addEventListener("input", () => { list.hidden ? open() : recompute(); });
  // keys stay here: Esc / Enter / the arrows do not reach the modals or the board underneath
  input.addEventListener("keydown", (e) => {
    e.stopPropagation();
    if (e.key === "Escape") {
      e.preventDefault();
      if (!list.hidden) close(); else input.blur();
    } else if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      if (list.hidden) { open(); return; }
      if (!rows.length) return;
      active = (active + (e.key === "ArrowDown" ? 1 : -1) + rows.length) % rows.length;
      paint();
    } else if (e.key === "Enter" && !e.isComposing) {
      e.preventDefault();
      if (list.hidden) { open(); return; }
      run(active, e.metaKey || e.ctrlKey);
    }
  });

  return wrap;
}
