// omnibox-logic.js: the pure part of the shared search / ask field in the top bar (omnibox.js).
// No DOM and no imports, so it runs under `node --test scripts/jstest/`.

const MAX_TASKS = 6;
const MAX_PROJECTS = 5;
const MAX_RECENT = 8;

// fold: lowercase, no diacritics ("sterge" finds "Șterge")
export const fold = (s) => String(s || "").normalize("NFD").replace(/[̀-ͯ]/g, "").toLowerCase();

// taskMatcher: the board's search rule. An empty text matches everything; otherwise the title (folded) contains
// the text, or the text is a task number (T-215, t215, 215).
export function taskMatcher(query) {
  const q = fold(String(query || "").trim());
  const num = /^(?:t-?)?(\d+)$/.exec(q)?.[1];
  return (t) => !q || fold(t.title).includes(q) || (!!num && String(t.number) === num);
}

// rankProjects: without text, the recents (in their order), then the favorites, then the rest; the current project last.
// With text: the name starts with the text, the name contains it, the category contains it; ties keep the order above.
export function rankProjects(projects, q, recent, currentId) {
  const base = (p) => {
    const r = recent.indexOf(p.id);
    return (p.id === currentId ? 1e6 : 0) + (r >= 0 ? r : (p.favorite ? 1000 : 2000));
  };
  const needle = String(q || "").trim().toLowerCase();
  const tier = (p) => {
    if (!needle) return 0;
    const name = p.name.toLowerCase();
    if (name.startsWith(needle)) return 0;
    if (name.includes(needle)) return 1;
    if ((p.category || "").toLowerCase().includes(needle)) return 2;
    return -1;
  };
  return projects
    .map((p, i) => ({ p, t: tier(p), b: base(p), i }))
    .filter((x) => x.t >= 0)
    .sort((a, b) => a.t - b.t || a.b - b.b || a.i - b.i)
    .map((x) => x.p);
}

// omniRows: what the dropdown shows for the text q.
//   empty text   -> the recent projects (max 8)
//   with text    -> the current project's tasks (open ones first, then Done by most recent; max 6), then projects (max 5)
//   no match     -> one "send" row to the root lead (root = {id, name}), or "none" without one
export function omniRows({ q, tasks = [], projects = [], recent = [], currentId = null, root = null }) {
  const text = String(q || "").trim();
  if (!text) {
    return rankProjects(projects, "", recent, currentId).slice(0, MAX_RECENT).map((project) => ({ kind: "project", project }));
  }
  const match = taskMatcher(text);
  const found = tasks.filter((t) => t.status !== "archived" && match(t));
  const open = found.filter((t) => t.status !== "done");
  const done = found.filter((t) => t.status === "done")
    .sort((a, b) => (Date.parse(b.updatedAt) || 0) - (Date.parse(a.updatedAt) || 0));
  const rows = [
    ...[...open, ...done].slice(0, MAX_TASKS).map((task) => ({ kind: "task", task })),
    ...rankProjects(projects, text, recent, currentId).slice(0, MAX_PROJECTS).map((project) => ({ kind: "project", project })),
  ];
  if (rows.length) return rows;
  return root ? [{ kind: "send", text, root }] : [{ kind: "none" }];
}

// enterAction: what Enter does on the selected row (an index out of range = the first row); null = nothing
export function enterAction(rows, active, { newTab = false } = {}) {
  if (!rows.length) return null;
  const row = rows[active] ?? rows[0];
  switch (row.kind) {
    case "task": return { type: "task", id: row.task.id };
    case "project": return { type: "project", id: row.project.id, newTab };
    case "send": return { type: "send", text: row.text, agentId: row.root.id };
    default: return null;
  }
}
