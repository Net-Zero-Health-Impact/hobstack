import { api } from "./api.js";
import { el, avatar, field, toast, kindOf, clock, topbar } from "./ui.js";
import { projectCommands } from "./commands.js";
import { libraryInstalls } from "./library-cards.js";
import { ALL, savedCategory, saveCategory, loadCategories, categoryInput } from "./category.js";
import { rememberProjects } from "./project-cache.js";

export async function projectsView(root) {
  const [projects, setups] = await Promise.all([api("/api/projects"), api("/api/setup").catch(() => [])]);
  rememberProjects([...projects]); // the switcher (Cmd/Ctrl+K) takes it from here, without a new request
  const setupBox = el("div", { class: "setups" });
  const search = el("input", {
    type: "search", class: "search", placeholder: "Search projects", "aria-label": "Search projects",
    oninput: () => filter(),
  });
  // favorites first; otherwise the server's order (by id)
  projects.sort((a, b) => Number(b.favorite) - Number(a.favorite));
  const peak = Math.max(1, ...projects.flatMap((p) => p.activity || [])); // the same scale on all rows
  const rows = projects.map((p) => ({ p, tr: projectRow(p, peak, (c) => pickCategory(c)) }));
  // categories: only filters on top (the list stays a single one, without groups), when at least one project has a category.
  // "" = no category (the last filter); ALL = all
  const hasCats = projects.some((p) => p.category);
  const cats = [...new Set(projects.map((p) => p.category || ""))]
    .sort((a, b) => (a === "") - (b === "") || a.localeCompare(b, undefined, { sensitivity: "base" }));
  let current = savedCategory();
  if (current !== ALL && !cats.includes(current)) current = ALL;
  const tbody = el("tbody", {}, rows.map((r) => r.tr));
  const none = el("tr", { hidden: true }, el("td", { colspan: 8, class: "hint" }, "No project matches."));
  tbody.append(none);
  const chips = hasCats ? el("div", { class: "cat-filter", role: "group", "aria-label": "Categories" }) : null;
  function drawChips() {
    if (!chips) return;
    const count = (c) => projects.filter((p) => (p.category || "") === c).length;
    const opts = [[ALL, "All", projects.length], ...cats.map((c) => [c, c || "Uncategorized", count(c)])];
    chips.replaceChildren(...opts.map(([value, label, n]) => el("button", {
      type: "button", class: "seg" + (value === current ? " active" : ""), "aria-pressed": String(value === current),
      onclick: () => pickCategory(value),
    }, label, el("span", { class: "cat-count" }, n))));
  }
  function pickCategory(value) {
    current = value;
    saveCategory(value);
    drawChips();
    filter();
  }
  function filter() {
    const q = search.value.trim().toLowerCase();
    let shown = 0;
    for (const r of rows) {
      const on = (current === ALL || (r.p.category || "") === current) && (!q || r.p.name.toLowerCase().includes(q) ||
        (r.p.goal || "").toLowerCase().includes(q) || (r.p.category || "").toLowerCase().includes(q));
      r.tr.hidden = !on;
      if (on) shown++;
    }
    none.hidden = shown > 0;
  }
  drawChips();
  root.append(
    topbar("projects",
      el("span", { class: "grow" }),
      projects.length > 5 || hasCats ? search : null,
      el("a", { class: "btn ghost", href: "#/setup", title: "Pick a folder; the AI proposes the project and the team" }, "\u2726 New project with AI"),
      el("a", { class: "btn primary", href: "#/new" }, "Create project")),
    el("div", { class: "page projects-page" },
      setupBox,
      chips,
      projects.length
        ? el("table", { class: "ptable" },
          el("thead", {}, el("tr", {},
            el("th", { class: "p-star-col", "aria-label": "Favorite" }, "\u2605"),
            el("th", {}, "Name"), el("th", { class: "hide-xs" }, "Lead"), el("th", { class: "hide-sm" }, "Team"),
            el("th", {}, "Progress"), el("th", { class: "hide-md", title: "Runs started per day, today last" }, "Activity \u00b7 7d"),
            el("th", { class: "hide-md" }, "Links"), el("th", { class: "num hide-xs" }, "Total cost"))),
          tbody)
        : el("div", { class: "empty-state" },
          el("h2", {}, "No projects yet"),
          el("p", {}, "Point HobStack at a folder and let the AI propose a team, or start with just a lead."),
          el("div", { class: "actions" },
            el("a", { class: "btn primary", href: "#/setup" }, "\u2726 New project with AI"),
            el("a", { class: "btn", href: "#/new" }, "Create project")))));

  filter(); // the saved filter and the search, after the rows are in the page

  // the wizard analyses run on the server; while one is running, we check
  // the list every few seconds to see when it is ready
  let timer = null;
  let closed = false;
  function draw(list) {
    setupBox.replaceChildren(...list.map((s) => setupCard(s, refresh)));
    clearTimeout(timer);
    if (!closed && list.some((s) => s.status === "running")) timer = setTimeout(refresh, 3000);
  }
  async function refresh() {
    if (closed) return;
    try { draw(await api("/api/setup")); } catch (err) { toast(err.message); }
  }
  draw(setups);
  return () => { closed = true; clearTimeout(timer); };
}

const SETUP_STATUS = {
  running: "Analyzing\u2026", ready: "Ready to review", failed: "Failed", stopped: "Stopped",
};

// setupCard: a "New project with AI" analysis (or for an existing folder,
// when s.projectId is set), started or finished.
function setupCard(s, refresh) {
  const href = `#/setup/${s.id}`;
  const act = (fn) => async (e) => {
    e.target.disabled = true;
    try { await fn(); } catch (err) { toast(err.message); }
    refresh();
  };
  const stop = act(() => api(`/api/setup/${s.id}/stop`, { method: "POST" }));
  const dismiss = act(() => api(`/api/setup/${s.id}`, { method: "DELETE" }));
  // Retry starts a new analysis of the same kind: for an existing folder or a new project
  const retry = act(async () => {
    const next = s.projectId
      ? await api(`/api/projects/${s.projectId}/folders/${s.folderId}/setup`, { method: "POST", body: { description: s.description, model: s.model } })
      : await api("/api/setup", { method: "POST", body: { workdirs: s.workdirs, description: s.description, model: s.model, accountId: s.accountId || 0 } });
    await api(`/api/setup/${s.id}`, { method: "DELETE" });
    location.hash = `#/setup/${next.id}`;
  });
  const text = s.status === "failed" ? s.error
    : s.proposal?.goal || s.description || (s.workdirs || []).join(", ");
  const buttons = {
    running: [el("a", { class: "btn", href }, "Watch"), el("button", { type: "button", class: "btn", onclick: stop }, "Stop")],
    ready: [el("a", { class: "btn primary", href }, "Review proposal"), el("button", { type: "button", class: "btn", onclick: dismiss }, "Dismiss")],
  }[s.status] || [el("button", { type: "button", class: "btn primary", onclick: retry }, "Retry"),
    el("button", { type: "button", class: "btn", onclick: dismiss }, "Dismiss")];
  const agents = s.proposal?.agents?.length;
  return el("div", { class: `card setup-card setup-${s.status}` },
    el("div", { class: "card-top" },
      el("a", { class: "card-title", href }, s.title || "New project"),
      el("span", { class: `pill pill-setup-${s.status}` }, SETUP_STATUS[s.status] || s.status)),
    el("p", { class: `clamp ${s.status === "failed" ? "err" : "muted"}` }, text),
    el("span", { class: "hint" },
      (s.projectId ? "Agents with AI" : "New project with AI") + " \u00b7 started " + clock(s.createdAt) + (agents ? ` \u00b7 ${agents} agents proposed` : "")),
    el("div", { class: "card-actions" }, buttons));
}

// needsCount: how many things wait for the user on the project ("N need you"): questions, blocked tasks, access requests,
// requests for new agents, work requests, things to fill in, proposals for Library, the Claude account down
export function needsCount(p) {
  return (p.openQuestions || 0) + (p.stuckTasks || 0) + (p.accessRequests || 0) + (p.agentRequests || 0) + (p.workRequests || 0)
    + (p.fillIns || 0) + (p.libraryProposals || 0) + (p.mcpRequests || 0) + (p.accountError ? 1 : 0);
}

// projectRow: a row of the projects table; a click anywhere on the row opens the project.
// peak: the highest daily activity in the table (the bars have the same scale on all rows;
// square root, so a day with 250 runs does not make the days with 5 invisible).
// projectRow: a row of the Projects table; onCategory(category) on click of the category label
function projectRow(p, peak, onCategory) {
  const pct = p.total ? Math.round((p.done / p.total) * 100) : 0;
  const asks = needsCount(p);
  const href = `#/p/${p.id}`;
  const lead = p.team.find((m) => m.isRoot) || p.team[0];
  const shown = p.team.slice(0, 3);
  const state = p.status === "Paused" ? "paused" : p.status === "Running" ? "running" : "idle";
  const star = el("button", { type: "button", class: "p-star" });
  const paintStar = () => {
    star.textContent = p.favorite ? "\u2605" : "\u2606";
    star.classList.toggle("on", !!p.favorite);
    star.setAttribute("aria-pressed", String(!!p.favorite));
    star.setAttribute("aria-label", p.favorite ? `Remove ${p.name} from favorites` : `Add ${p.name} to favorites`);
    star.title = p.favorite ? "Favorite" : "Add to favorites";
  };
  star.addEventListener("click", async () => {
    p.favorite = !p.favorite;
    paintStar();
    try {
      await api(`/api/projects/${p.id}/favorite`, { method: "PUT", body: { favorite: p.favorite } });
    } catch (err) {
      p.favorite = !p.favorite; // back to the real state
      paintStar();
      toast(err.message);
    }
  });
  paintStar();
  const activity = p.activity || [];
  return el("tr", {
    class: asks > 0 ? "needs-you-row" : null,
    onclick: (e) => { if (!e.target.closest("a, button")) location.hash = href; },
  },
    el("td", { class: "p-star-col" }, star),
    el("td", {}, el("div", { class: "p-name" },
      el("div", { class: "p-title" },
        el("a", { href }, p.name,
          asks ? el("span", { class: "badge-needs-you" }, `${asks} ${asks === 1 ? "needs" : "need"} you`) : null,
          p.autonomy ? el("span", { class: "badge-auto", title: "Agents don't ask you questions" }, "autonomous") : null,
          p.accountName ? el("span", { class: "badge-account", title: "Claude account used by this project" }, p.accountName) : null),
        p.category ? el("button", { type: "button", class: "badge-cat", title: `Show only ${p.category}`,
          onclick: () => onCategory(p.category) }, p.category) : null),
      el("span", { class: "p-sub", title: p.goal || "" },
        el("span", { class: `p-state ${state}` }, p.status), p.goal ? " \u00b7 " + p.goal : ""))),
    el("td", { class: "hide-xs" }, lead ? el("span", { class: "p-lead" }, avatar(lead.name, kindOf(lead), 30), lead.name) : el("span", { class: "hint" }, "\u2014")),
    el("td", { class: "hide-sm" }, p.team.length > 4
      ? el("span", { class: "avatars" }, el("span", { class: "stack" }, shown.map((m) => avatar(m.name, kindOf(m), 28)),
        el("span", { class: "avatar more", style: "--size:28px" }, `+${p.team.length - shown.length}`)))
      : el("span", { class: "stack" }, p.team.map((m) => avatar(m.name, kindOf(m), 28)))),
    el("td", {}, el("div", { class: "p-progress" },
      el("div", { class: "bar" }, el("div", { class: "bar-fill", style: `width:${pct}%` })),
      el("span", {}, p.total ? `${p.done}/${p.total}` : "\u2014"))),
    el("td", { class: "hide-md" }, el("span", {
      class: "p-activity", role: "img",
      "aria-label": `Runs in the last 7 days: ${activity.reduce((a, b) => a + b, 0)}`,
      title: activity.map((n, i) => `${dayLabel(6 - i)}: ${n} ${n === 1 ? "run" : "runs"}`).join("\n"),
    }, activity.map((n) => el("span", { class: "p-day" + (n ? " on" : ""), style: n ? `height:${Math.max(4, Math.round(Math.sqrt(n / peak) * 28))}px` : null })))),
    el("td", { class: "hide-md" }, el("span", { class: "p-links" + (p.links ? " has" : ""), title: p.links ? `${p.links} linked ${p.links === 1 ? "project" : "projects"}` : "No linked projects" }, `\u2194 ${p.links || 0}`)),
    el("td", { class: "num hide-xs" }, p.costUsd > 0 || p.tokens > 0
      ? el("div", { class: "p-cost" }, el("strong", {}, money(p.costUsd)), p.tokens > 0 ? el("span", {}, `${compact(p.tokens)} tokens`) : null)
      : el("span", { class: "hint" }, "\u2014")));
}

// formTabs: the Instructions tabs. General / Team / Linked projects / Commands are panes inside the form (attached
// with t.attach; Save sends the fields of all of them), Skills / MCP servers / Tools are one Library list each, next
// to the form. The panes stay in the page (hidden), so an unsaved field is not lost when switching tabs; the address
// changes through replaceState (without hashchange, so without redrawing the page). Tools appears only if the project has tools.
function formTabs(id, form) {
  const panes = new Map(); // tab -> its pane (the form's panes are attached after the form is built)
  const buttons = new Map();
  const counts = new Map();
  const t = { bar: el("div", { class: "modal-tabs form-tabs", role: "tablist" }), panes, current: "general" };
  for (const [key, label, kind] of FORM_TABS) {
    const count = el("span", { class: "count" });
    const b = el("button", { type: "button", class: "tab", role: "tab", hidden: key === "tools",
      onclick: () => t.select(key, true) }, label, count);
    buttons.set(key, b);
    counts.set(key, count);
    t.bar.append(b);
    panes.set(key, kind ? el("div", { role: "tabpanel", class: "form-tab-pane", hidden: true },
      libraryInstalls(id, kind, paintCounts)) : null);
  }
  t.panels = [...panes.values()].filter(Boolean);
  t.attach = (key, pane) => { pane.setAttribute("role", "tabpanel"); panes.set(key, pane); };
  // paintCounts: how many items are on for each tab (from the project's whole list)
  function paintCounts(rows) {
    for (const [key, , kind] of FORM_TABS) {
      if (!kind) continue;
      const n = rows.filter((r) => r.item.kind === kind && r.installed).length;
      counts.get(key).textContent = n ? String(n) : "";
      if (key === "tools") buttons.get(key).hidden = !rows.some((r) => r.item.kind === "tool") && t.current !== "tools";
    }
  }
  t.select = (key, push) => {
    t.current = key;
    if (key === "tools") buttons.get(key).hidden = false;
    for (const [k, b] of buttons) b.setAttribute("aria-selected", String(k === key));
    for (const [k, p] of panes) if (p) p.hidden = k !== key;
    form().hidden = !FORM_PANES.includes(key);
    if (push) history.replaceState(null, "", `#/p/${id}/edit${key === "general" ? "" : "?tab=" + key}`);
  };
  return t;
}

// dayLabel: "today", "yesterday" or a short date, for the activity days
function dayLabel(ago) {
  if (ago === 0) return "Today";
  if (ago === 1) return "Yesterday";
  const d = new Date();
  d.setDate(d.getDate() - ago);
  return d.toLocaleDateString("en-US", { weekday: "short", month: "short", day: "numeric" });
}

// money: "$3,251.78"
const money = (v) => "$" + (v || 0).toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 });

// compact: 52400000 -> "52.4M", 910000 -> "910k"
function compact(n) {
  if (n >= 1e9) return (n / 1e9).toFixed(1).replace(/\.0$/, "") + "B";
  if (n >= 1e6) return (n / 1e6).toFixed(1).replace(/\.0$/, "") + "M";
  if (n >= 1e3) return Math.round(n / 1e3) + "k";
  return String(n);
}

// the Instructions tabs (existing project): the form's panes, then the Library items by type
const FORM_TABS = [["general", "General"], ["team", "Team"], ["links", "Linked projects"], ["commands", "Commands"],
  ["skills", "Skills", "skill"], ["mcp", "MCP servers", "mcp"], ["tools", "Tools", "tool"]];
const FORM_PANES = ["general", "team", "links", "commands"];

export async function projectFormView(root, id, startTab) {
  const p = id
    ? await api(`/api/projects/${id}`)
    : { name: "", goal: "", context: "", folders: [], maxParallel: 0, budgetUsd: 0 };

  const name = el("input", { type: "text", value: p.name, placeholder: "e.g. HoReCa QR", required: true, maxlength: 80 });
  // category: an existing one (the list opens on focus) or a new one
  const category = categoryInput(p.category || "", await loadCategories());
  const goal = el("textarea", { value: p.goal, placeholder: "An MVP and a clickable prototype for QR sign-ups." });
  const context = el("textarea", { value: p.context, rows: 7, placeholder: "Stack, conventions, what is already decided, what is off-limits." });
  // the "Choose..." button appears only if the server can open the native dialog
  let canPick = false;
  try { canPick = (await api("/api/info")).canPickFolder; } catch { /* no button */ }
  // folders: a project can have several parts (e.g. Client + Landing); the first is the default
  const folders = foldersEditor(p.folders?.length ? p.folders : [{ id: 0, name: "", path: "", context: "" }],
    canPick, p.agents || [], id);
  // 0 = no limit; in the form it appears as an empty field
  const parallel = el("input", { type: "number", min: 1, max: 100, value: p.maxParallel || "", placeholder: "no limit" });
  const budget = el("input", { type: "number", min: 0.05, max: 100, step: 0.05, value: p.budgetUsd || "", placeholder: "no limit" });

  const autonomy = el("input", { type: "checkbox", checked: !!p.autonomy });
  // agent sessions: new session per task and the threshold above which the chat hands over and resets
  const taskSessions = el("input", { type: "checkbox", checked: !!p.taskSessions });
  const contextLimit = el("select", { value: String(p.contextLimit || 0) },
    [[0, "Off"], [100000, "100K tokens"], [200000, "200K tokens"], [300000, "300K tokens"], [500000, "500K tokens"]]
      .map(([v, label]) => el("option", { value: String(v) }, label)));
  // the Claude account: Default (the logged-in CLI) or an account from Settings
  let accounts = [];
  let accountsLoaded = false; // without the list we do not know the account: Save does not send accountId (stays unchanged)
  try { accounts = await api("/api/accounts"); accountsLoaded = true; } catch { /* only Default */ }
  const currentAccount = String(p.accountId || 0);
  const account = el("select", { value: currentAccount },
    el("option", { value: "0" }, "Default · the logged-in CLI"),
    accounts.map((a) => el("option", { value: String(a.id) }, a.name)));
  const accountNote = el("p", { class: "hint warn", hidden: true },
    "Agents start new Claude sessions on the new account. Earlier messages stay saved. Stop the team first if it is working.");
  account.addEventListener("change", () => { accountNote.hidden = !id || account.value === currentAccount; });
  const formId = `project-form-${id || "new"}`;
  const tabs = id ? formTabs(id, () => document.getElementById(formId)) : null;
  // the form's panes: on an existing project each one is a tab, on a new project they are all shown one under the other
  const generalPane = el("div", { class: "form-pane two-col" },
    el("section", { class: "section" },
      el("h2", {}, "Brief"),
      field("Name", name),
      field("Category \u00b7 filters projects in the list", category.el),
      field("Goal \u00b7 what done looks like", goal),
      field("Shared context \u00b7 every agent reads it", context)),
    el("section", { class: "section" },
      el("div", { class: "section-head" },
        el("h2", {}, "Folders"),
        el("button", { type: "button", class: "btn small", onclick: () => folders.add() }, "+ Add folder")),
      el("p", { class: "hint" }, "A folder can be a repo or a plain folder. Each agent works and writes in its own folder and can read the others. The first folder is the default."),
      folders.el));
  const teamPane = el("div", { class: "form-pane two-col" },
    el("section", { class: "section" },
      el("h2", {}, "How the team works"),
      el("div", { class: "row" },
        field("Parallel workers", parallel),
        field("Budget per run (USD)", budget)),
      el("p", { class: "hint" }, "Both are optional: leave them empty for no limit. The budget only matters if you use an API key (with a subscription you do not pay per run); when set, a run stops once it reaches it. Agents that report directly to you do not count toward the limit."),
      field("Claude account", account, accounts.length ? "Which subscription the agents use." : "Add other accounts in Settings."),
      accountNote,
      el("label", { class: "check toggle-row" }, autonomy,
        el("span", { class: "grow" }, el("strong", {}, "Full autonomy"),
          el("span", { class: "hint" }, "Agents don't ask you questions; the root lead decides what you would decide. You still get access requests."))),
      id && notifySwitch(id, p.notify !== false),
      !id && el("p", { class: "hint" }, "You get a default lead. Add workers from the project page.")),
    el("section", { class: "section" },
      el("h2", {}, "Agent sessions"),
      el("label", { class: "check toggle-row" }, taskSessions,
        el("span", { class: "grow" }, el("strong", {}, "Fresh session per task"),
          el("span", { class: "hint" }, "Each task starts its own Claude session instead of continuing the agent's chat. Cheaper; agents rely on the project memory for what they learned."))),
      field("Clear an agent's session after", contextLimit,
        "When an agent's chat session grows past this, it saves its lessons to memory and starts a new session.")));
  const linksPane = id ? el("div", { class: "form-pane" }, linksSection(id, p.links || [], category.input)) : null;
  const commandsPane = id ? el("div", { class: "form-pane" }, projectCommands(id)) : null;
  if (id) {
    tabs.attach("general", generalPane);
    tabs.attach("team", teamPane);
    tabs.attach("links", linksPane);
    tabs.attach("commands", commandsPane);
  }
  root.append(
    topbar([["Projects", "#/"], ...(id ? [[p.name, `#/p/${id}`]] : []), [id ? "Instructions" : "New project", null]],
      el("span", { class: "grow" }),
      id && el("button", { type: "button", class: "btn ghost danger", onclick: remove }, "Delete project"),
      el("a", { class: "btn ghost", href: id ? `#/p/${id}` : "#/" }, "Cancel"),
      el("button", { type: "submit", form: formId, class: "btn primary" }, id ? "Save" : "Create project")),
    el("div", { class: "page" + (id ? " instr-page" : "") },
      id && tabs.bar,
      el("form", { class: "form project-form", id: formId, onsubmit: save },
        generalPane, teamPane, linksPane, commandsPane),
      id && tabs.panels));
  if (id) tabs.select(tabs.panes.has(startTab) ? startTab : "general", false);
  // a field that does not validate (e.g. an empty name) on a hidden tab: show its tab first, so the browser can point at it
  if (id) document.getElementById(formId).addEventListener("invalid", (e) => {
    for (const [k, pane] of tabs.panes) if (pane?.contains(e.target) && tabs.current !== k) tabs.select(k, true);
  }, true);
  if (!id || tabs.current === "general") name.focus();

  async function save(e) {
    e.preventDefault();
    const body = {
      name: name.value, goal: goal.value, context: context.value, folders: folders.values(), category: category.input.value.trim(),
      maxParallel: Number(parallel.value) || 0, budgetUsd: Number(budget.value) || 0,
      autonomy: autonomy.checked,
      taskSessions: taskSessions.checked, contextLimit: Number(contextLimit.value) || 0,
      ...(accountsLoaded && account.value !== "" ? { accountId: Number(account.value) } : {}),
    };
    try {
      const saved = id
        ? await api(`/api/projects/${id}`, { method: "PUT", body })
        : await api("/api/projects", { method: "POST", body });
      location.hash = `#/p/${saved.id}`;
    } catch (err) {
      toast(err.message);
    }
  }

  async function remove() {
    if (!confirm(`Delete project ${p.name}? Tasks and conversations will be lost. The working folder is left untouched.`)) return;
    try {
      await api(`/api/projects/${id}`, { method: "DELETE" });
      location.hash = "#/";
    } catch (err) {
      toast(err.message);
    }
  }
}

// notifySwitch: the project's system notifications; saved immediately (like the star), not with the form.
function notifySwitch(projectId, on) {
  const input = el("input", { type: "checkbox", checked: on });
  input.addEventListener("change", async () => {
    try {
      await api(`/api/projects/${projectId}/notify`, { method: "PUT", body: { on: input.checked } });
    } catch (err) {
      input.checked = !input.checked;
      toast(err.message);
    }
  });
  return el("label", { class: "check toggle-row" }, input,
    el("span", { class: "grow" }, el("strong", {}, "Notifications"),
      el("span", { class: "hint" }, "System notifications for this project: when it finishes and when something needs you.")));
}

// linksSection: the linked projects (their agents can ask each other questions and request work).
// Links are saved immediately, not with the form.
// categoryField: the Category field of the form; with a category, the list shows only the projects in it (existing
// links stay, whatever their category).
function linksSection(projectId, initial, categoryField) {
  let links = initial;
  const list = el("div", { class: "link-rows" });
  const select = el("select", {});
  const addBtn = el("button", { type: "button", class: "btn small", onclick: add }, "Link");

  let all = null;
  async function refresh() {
    try { all = await api("/api/projects"); } catch (err) { all = all || []; toast(err.message); }
    draw();
  }

  function draw() {
    const cat = (categoryField?.value || "").trim().toLowerCase();
    const linked = new Set(links.map((l) => l.projectId));
    const free = all.filter((p) => p.id !== projectId && !linked.has(p.id) &&
      (!cat || (p.category || "").trim().toLowerCase() === cat));
    const none = cat ? `No other projects in ${categoryField.value.trim()}` : "No other projects";
    select.replaceChildren(el("option", { value: "" }, free.length ? "Link a project..." : none),
      ...free.map((p) => el("option", { value: p.id }, p.name)));
    select.disabled = addBtn.disabled = !free.length;
    list.replaceChildren(...(links.length ? links.map(row) : [el("p", { class: "hint" }, "No linked projects.")]));
  }

  function row(l) {
    return el("div", { class: "link-row" },
      el("a", { href: `#/p/${l.projectId}` }, l.name),
      el("button", { type: "button", class: "btn small danger", onclick: () => remove(l) }, "Remove"));
  }

  async function add() {
    if (!select.value) return;
    try {
      const l = await api(`/api/projects/${projectId}/links`, { method: "POST", body: { projectId: Number(select.value) } });
      links = [...links, l];
      await refresh();
    } catch (err) { toast(err.message); }
  }

  async function remove(l) {
    if (!confirm(`Unlink ${l.name}? Open questions and unapproved requests between the two projects are closed.`)) return;
    try {
      await api(`/api/projects/${projectId}/links/${l.projectId}`, { method: "DELETE" });
      links = links.filter((x) => x.projectId !== l.projectId);
      await refresh();
    } catch (err) { toast(err.message); }
  }

  // the category changes in the form (typed or chosen from the list): the list is rebuilt
  for (const ev of ["input", "change"]) categoryField?.addEventListener(ev, () => { if (all) draw(); });
  refresh();
  return el("section", { class: "section" },
    el("h2", {}, "Linked projects", el("span", { class: "hint" }, " \u00b7 agents can ask each other")),
    el("p", { class: "hint" }, "Agents of linked projects can ask each other questions; leads can request work, which you approve in Needs you. Linking or unlinking restarts the agents' Claude sessions on their next run."),
    list,
    el("div", { class: "link-add" }, select, addBtn));
}

// foldersEditor: the Name / Path / Context rows of the project form.
// agents: for the warning when deleting a folder that has agents.
// projectId: for a saved project, each saved folder has "Set up agents with AI".
function foldersEditor(initial, canPick, agents, projectId) {
  const box = el("div", { class: "folder-rows" });
  const rows = [];

  function add(f = { id: 0, name: "", path: "", context: "" }) {
    const name = el("input", { type: "text", value: f.name, maxlength: 40, placeholder: "e.g. Client" });
    const path = el("input", { type: "text", value: f.path,
      placeholder: rows.length ? "e.g. ~/code/probe-landing" : "empty = ~/HobStack/<project name>" });
    const context = el("textarea", { value: f.context, rows: 3, maxlength: 20000,
      placeholder: "Stack, build/test commands, conventions for this folder." });
    const pickBtn = canPick && el("button", { type: "button", class: "btn", onclick: () => pickInto(path, pickBtn) }, "Browse...");
    const r = { id: f.id || 0, name, path, context };
    // the context can be copied from the folder's CLAUDE.md: automatically when you choose
    // the path and the field is empty, or anytime from the button (the text stays editable)
    const ctxHint = el("span", { class: "hint" });
    const loadBtn = el("button", { type: "button", class: "btn small", onclick: () => loadClaudeMd(true) }, "Load CLAUDE.md");
    async function loadClaudeMd(manual) {
      const p = path.value.trim();
      if (!p) {
        if (manual) toast("Choose the folder path first.");
        return;
      }
      if (!manual && context.value.trim()) return;
      let res;
      try {
        res = await api(`/api/folder-context?path=${encodeURIComponent(p)}`);
      } catch (err) {
        if (manual) toast(err.message);
        return;
      }
      if (!res.found) {
        ctxHint.textContent = manual ? "There is no CLAUDE.md in this folder." : "";
        return;
      }
      const current = context.value.trim();
      if (!manual && current) return; // the user typed in the meantime
      if (manual && current && current !== res.content && !confirm("Replace the current context with the folder's CLAUDE.md?")) return;
      context.value = res.content;
      ctxHint.textContent = res.truncated ? "Loaded from CLAUDE.md (cut to 20000 characters)." : "Loaded from CLAUDE.md.";
    }
    path.addEventListener("change", () => loadClaudeMd(false));
    const ctxField = field("Context for this folder", context);
    ctxField.insertBefore(el("div", { class: "field-head" }, ctxField.querySelector("label"), loadBtn), context);
    ctxField.append(ctxHint);
    r.removeBtn = el("button", { type: "button", class: "btn small danger", onclick: () => remove(r) }, "Remove folder");
    // only for already saved folders: the wizard works on the folder from the database
    const aiBtn = f.id && projectId ? el("a", { class: "btn small", href: `#/setup/folder/${projectId}/${f.id}`,
      title: "An AI reads this folder and proposes agents for it. Save your changes first." }, "Set up agents with AI") : null;
    r.el = el("div", { class: "folder-row" },
      el("div", { class: "row" }, field("Name", name), field("Path", el("div", { class: "input-row" }, path, pickBtn))),
      ctxField,
      el("div", { class: "actions" }, aiBtn, el("span", { class: "grow" }), r.removeBtn));
    rows.push(r);
    draw();
    return name;
  }

  function remove(r) {
    if (rows.length === 1) return;
    // agents without folderId are in the first folder: when it is deleted they move to the next one
    const first = rows.indexOf(r) === 0;
    const n = r.id ? agents.filter((a) => a.folderId === r.id || (first && a.folderId == null)).length : 0;
    const label = r.name.value.trim() || r.path.value.trim() || "this folder";
    if (n && !confirm(`${n === 1 ? "1 agent works" : n + " agents work"} in ${label}. They will move to the first folder. Remove it?`)) return;
    rows.splice(rows.indexOf(r), 1);
    draw();
  }

  function draw() {
    box.replaceChildren(...rows.map((r) => r.el));
    for (const r of rows) r.removeBtn.hidden = rows.length === 1;
  }

  initial.forEach((f) => add(f));
  return {
    el: box,
    // only the rows added from the button take the focus (the initial ones do not)
    add: () => add().focus(),
    values: () => rows.map((r) => ({ id: r.id, name: r.name.value.trim(), path: r.path.value.trim(), context: r.context.value })),
  };
}

// pickInto opens the native dialog and puts the chosen path in the input.
async function pickInto(input, btn) {
  btn.disabled = true;
  btn.textContent = "Opening...";
  try {
    const r = await api("/api/pick-folder", { method: "POST" });
    if (r && r.path) {
      input.value = r.path; // 204 = they gave up
      input.dispatchEvent(new Event("change")); // as on typing by hand (e.g. loads CLAUDE.md)
    }
  } catch (err) {
    toast(err.message);
  } finally {
    btn.disabled = false;
    btn.textContent = "Browse...";
  }
}
