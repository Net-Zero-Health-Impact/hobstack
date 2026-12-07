// onboarding-logic.js: the pure part of the intro and the page tips (onboarding.js).
// No DOM and no imports, so it runs under `node --test scripts/jstest/*.test.mjs`.

const SECTIONS = ["tasks", "team", "files", "memory", "map", "brainstorm", "stats"];
const LEGACY = { "task-uri": "tasks", "echipa": "team", "fisiere": "files", "agent": "team" };

// pageKey: the tip key of a page from its hash, or null for pages with no tip (add MCP / skill, unknown).
// Inside a project the key is the section, with the same fallback as workspace.parseWorkspaceRoute (Tasks).
export function pageKey(hash) {
  const h = (hash || "#/").split("?")[0];
  if (/^#\/?$/.test(h)) return "projects";
  if (h === "#/new") return "new";
  if (/^#\/setup(\/|$)/.test(h)) return "setup";
  if (/^#\/settings(\/\w+)?\/?$/.test(h)) return "settings";
  if (/^#\/library\/(tools|skills|mcp)\/?$/.test(h)) return "library";
  if (/^#\/library\/item\/\d+$/.test(h)) return "library-item";
  const p = h.match(/^#\/p\/\d+(\/.*)?$/);
  if (!p) return null;
  const parts = (p[1] || "").split("/").filter(Boolean);
  if (parts[0] === "edit") return "project-edit";
  if (parts[0] === "agents" && parts[1] === "new") return "new-agent";
  const section = LEGACY[parts[0]] || parts[0];
  return SECTIONS.includes(section) ? section : "tasks";
}

// parseSeen: the saved list of seen tip keys; anything broken counts as nothing seen.
export function parseSeen(raw) {
  try {
    const v = JSON.parse(raw);
    return Array.isArray(v) ? v.filter((x) => typeof x === "string") : [];
  } catch { return []; }
}

// withSeen: the list with key added once.
export function withSeen(list, key) {
  return list.includes(key) ? list.slice() : [...list, key];
}
