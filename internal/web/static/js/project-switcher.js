// The recently opened projects: the order used by the shared field (omnibox.js) and the recent rail.
// It lives in localStorage (ids only, max 20), updated on every entry into a project.

const RECENT_KEY = "hobstack-recent-projects";
const MAX_RECENT = 20;

export function readRecent() {
  try {
    const ids = JSON.parse(localStorage.getItem(RECENT_KEY) || "[]");
    return Array.isArray(ids) ? ids.filter((x) => Number.isInteger(x)) : [];
  } catch { return []; }
}

// touchRecent: project id goes first in the recents list
export function touchRecent(id) {
  const ids = [id, ...readRecent().filter((x) => x !== id)].slice(0, MAX_RECENT);
  try { localStorage.setItem(RECENT_KEY, JSON.stringify(ids)); } catch { /* without localStorage: only the order is lost */ }
}
