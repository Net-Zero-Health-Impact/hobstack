// project-tabs-logic.js: the pure part of closing the project tabs not opened for a while (project-tabs.js).
// No DOM and no imports, so it runs under `node --test scripts/jstest/*.test.mjs`.

// pruneTabs: ids = the tabs in order, seen = id -> when the project was last on screen (ms), maxAgeMs = 0 for never.
// The current project's time becomes now; a tab with no time yet (opened before the setting) starts counting now;
// the tabs not seen for longer than maxAgeMs close, except the current one. Only weekday time counts (weekdayMs):
// a tab left on Friday evening does not close over the weekend. Returns the tabs kept and their times.
export function pruneTabs(ids, seen, { now, maxAgeMs = 0, current = null }) {
  const times = {};
  for (const id of ids) {
    const t = Number(seen?.[id]);
    times[id] = id === current || !Number.isFinite(t) ? now : t;
  }
  const kept = maxAgeMs > 0 ? ids.filter((id) => id === current || weekdayMs(times[id], now) <= maxAgeMs) : ids.slice();
  const out = {};
  for (const id of kept) out[id] = times[id];
  return { ids: kept, seen: out };
}

// weekdayMs: how much of the time from `from` to `to` (ms) falls on Monday-Friday, in local time.
// Walks day by day (at most 400 days, older tabs are long past any limit anyway).
export function weekdayMs(from, to) {
  if (!(to > from)) return 0;
  let total = 0;
  let t = from;
  for (let i = 0; t < to && i < 400; i++) {
    const d = new Date(t);
    const next = new Date(d.getFullYear(), d.getMonth(), d.getDate() + 1).getTime(); // next local midnight
    const end = Math.min(next, to);
    const day = d.getDay(); // 0 = Sunday, 6 = Saturday
    if (day !== 0 && day !== 6) total += end - t;
    t = end;
  }
  if (t < to) total += (to - t) * 5 / 7; // past the walk: an approximation is enough
  return total;
}

// WEEK_LEGACY: "1 week" used to be 7 calendar days; with weekdays only it is 5 (tabMaxAge maps the old value)
export const WEEK_LEGACY = 7 * 24 * 3600e3;

// TAB_AGES: the choices in Settings > App (ms; 0 = never)
export const TAB_AGES = [
  [0, "Never"],
  [3600e3, "1 hour"],
  [4 * 3600e3, "4 hours"],
  [12 * 3600e3, "12 hours"],
  [24 * 3600e3, "1 day"],
  [3 * 24 * 3600e3, "3 days"],
  [5 * 24 * 3600e3, "1 week"],
];
