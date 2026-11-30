// project-tabs-logic.js: the pure part of closing the project tabs not opened for a while (project-tabs.js).
// No DOM and no imports, so it runs under `node --test scripts/jstest/*.test.mjs`.

// pruneTabs: ids = the tabs in order, seen = id -> when the project was last on screen (ms), maxAgeMs = 0 for never.
// The current project's time becomes now; a tab with no time yet (opened before the setting) starts counting now;
// the tabs not seen for longer than maxAgeMs close, except the current one. Returns the tabs kept and their times.
export function pruneTabs(ids, seen, { now, maxAgeMs = 0, current = null }) {
  const times = {};
  for (const id of ids) {
    const t = Number(seen?.[id]);
    times[id] = id === current || !Number.isFinite(t) ? now : t;
  }
  const kept = maxAgeMs > 0 ? ids.filter((id) => id === current || now - times[id] <= maxAgeMs) : ids.slice();
  const out = {};
  for (const id of kept) out[id] = times[id];
  return { ids: kept, seen: out };
}

// TAB_AGES: the choices in Settings > App (ms; 0 = never)
export const TAB_AGES = [
  [0, "Never"],
  [3600e3, "1 hour"],
  [4 * 3600e3, "4 hours"],
  [12 * 3600e3, "12 hours"],
  [24 * 3600e3, "1 day"],
  [3 * 24 * 3600e3, "3 days"],
  [7 * 24 * 3600e3, "1 week"],
];
