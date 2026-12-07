import { el, toneOf } from "./ui.js";
import { needsCount } from "./projects.js";
import { cachedProjects, projectsStale, loadProjects } from "./project-cache.js";
import { modKey } from "./code-explorer.js";
import { pruneTabs, WEEK_LEGACY } from "./project-tabs-logic.js";

// project-tabs.js: tabs with the projects, on the top bar's first row (ui.topbar), as in a browser. An open project
// joins the end of the queue on its own (max 8); x / middle click removes it; each tab remembers the last address in the project
// (Stats, Team...); Cmd/Ctrl+1..9 jumps to a tab. All in localStorage; it can be turned off from Settings > App, where
// the tabs not opened for a while can also be closed on their own (pruneTabs; the current tab never).

const KEY = "hobstack-tabs";             // the ids, in the order of the tabs
const ROUTES = "hobstack-tab-routes";    // id -> the last address in the project
const OFF = "hobstack-tabs-off";         // "1" = the tabs are off
const SEEN = "hobstack-tab-seen";        // id -> when the project was last on screen (ms)
const MAX_AGE = "hobstack-tabs-max-age"; // ms after which an unopened tab closes; missing / 0 = never
const MAX = 8;
const REFRESH_MS = 15000;
const KEY_HINT = /Mac|iPhone|iPad/.test(navigator.platform) ? "\u2318" : "Ctrl+";                // the projects' state (working / need you) is re-read this often

const strips = new Set(); // the rows of tabs in the top bars on the page

function load(key, fallback) {
  try { return JSON.parse(localStorage.getItem(key) || "null") ?? fallback; } catch { return fallback; }
}

function save(key, value) {
  try { localStorage.setItem(key, JSON.stringify(value)); } catch { /* no localStorage: only on this page */ }
}

function readTabs() {
  const ids = load(KEY, []);
  return Array.isArray(ids) ? ids.filter(Number.isInteger) : [];
}

export function tabsEnabled() {
  try { return localStorage.getItem(OFF) !== "1"; } catch { return true; }
}

export function setTabsEnabled(on) {
  try { on ? localStorage.removeItem(OFF) : localStorage.setItem(OFF, "1"); } catch { /* stays as it was */ }
  refreshTabs();
}

// tabMaxAge: Settings > App "Close tabs I haven't opened for" (ms, 0 = never)
export function tabMaxAge() {
  let v = Number(load(MAX_AGE, 0));
  if (v === WEEK_LEGACY) v = 5 * 24 * 3600e3; // "1 week" now counts 5 weekdays
  return Number.isFinite(v) && v > 0 ? v : 0;
}

export function setTabMaxAge(ms) {
  save(MAX_AGE, ms > 0 ? ms : 0);
  refreshTabs();
}

// prune: notes the current project as seen now and closes the tabs not seen for longer than the setting
function prune() {
  if (!tabsEnabled()) return;
  const ids = readTabs();
  const r = pruneTabs(ids, load(SEEN, {}), { now: Date.now(), maxAgeMs: tabMaxAge(), current: currentProject() });
  save(SEEN, r.seen);
  if (r.ids.length === ids.length) return;
  save(KEY, r.ids);
  const routes = load(ROUTES, {});
  for (const k of Object.keys(routes)) if (!r.ids.includes(Number(k))) delete routes[k];
  save(ROUTES, routes);
}

function currentProject() {
  const m = (location.hash || "").match(/^#\/p\/(\d+)/);
  return m ? Number(m[1]) : null;
}

// hrefOf: where the tab leads: the last address seen in the project, otherwise the board
function hrefOf(id) {
  const r = load(ROUTES, {})[id];
  return typeof r === "string" && r.startsWith(`#/p/${id}`) ? r : `#/p/${id}`;
}

// openTab: at every entry on a project address (app.js route). Remembers the address and puts the tab at the end.
export function openTab(id, hash) {
  let ids = readTabs();
  if (!ids.includes(id)) ids.push(id);
  while (ids.length > MAX) {
    const drop = ids.find((x) => x !== id); // the oldest that is not the current one
    ids = ids.filter((x) => x !== drop);
  }
  save(KEY, ids);
  const routes = load(ROUTES, {});
  for (const k of Object.keys(routes)) if (!ids.includes(Number(k))) delete routes[k];
  routes[id] = hash;
  save(ROUTES, routes);
  refreshTabs();
}

function closeTab(id) {
  const ids = readTabs();
  const i = ids.indexOf(id);
  const rest = ids.filter((x) => x !== id);
  save(KEY, rest);
  if (currentProject() === id) location.hash = rest.length ? hrefOf(rest[Math.min(i, rest.length - 1)]) : "#/";
  refreshTabs();
}

function draw(strip, projects) {
  const byId = new Map((projects || []).map((p) => [p.id, p]));
  const cur = currentProject();
  // with the tabs turned off, only the current project's tab
  const ids = tabsEnabled() ? readTabs() : (cur != null ? [cur] : []);
  const tabs = ids.filter((id) => byId.has(id)).map((id) => byId.get(id));
  strip.hidden = !tabs.length;
  strip.replaceChildren(...tabs.map((p, i) => {
    const [bg, ink] = toneOf(p.name);
    const needs = needsCount(p);
    // the project's state lives in the tab's tooltip (the bar has no status chips)
    const label = [p.name, p.status, p.category, needs ? `${needs} need you` : ""].filter(Boolean).join(" \u00b7 ");
    return el("a", {
      href: hrefOf(p.id), class: "ptab" + (p.id === cur ? " active" : ""), "aria-current": p.id === cur ? "page" : null,
      title: i < 9 ? `${label} \u00b7 ${KEY_HINT}${i + 1}` : label,
      onauxclick: (e) => { if (e.button === 1) { e.preventDefault(); closeTab(p.id); } },
    },
    el("span", { class: "ptab-ini", style: `background:${bg};color:${ink}`, "aria-hidden": "true" }, (p.name || "?").trim().charAt(0).toUpperCase()),
    el("span", { class: "ptab-name" }, p.name),
    p.status === "Running" ? el("span", { class: "dot working", title: "Working" }) : null,
    needs ? el("span", { class: "ptab-needs", title: `${needs} need you` }, String(needs)) : null,
    el("button", { type: "button", class: "ptab-x", title: "Close tab", "aria-label": `Close ${p.name}`,
      onclick: (e) => { e.preventDefault(); e.stopPropagation(); closeTab(p.id); } }, "×"));
  }));
}

// tabStrip: the tabs put in every top bar's first row (ui.topbar). Drawn immediately from the list in memory.
export function tabStrip() {
  const strip = el("nav", { class: "ptabs", "aria-label": "Project tabs", hidden: true });
  strips.add(strip);
  const cached = cachedProjects();
  if (cached) draw(strip, cached);
  return strip;
}

// refreshTabs: redraws the tabs; the projects list from memory, then from the server if it is old
export function refreshTabs(force) {
  for (const s of strips) if (!s.isConnected) strips.delete(s);
  prune();
  const paint = (list) => strips.forEach((s) => draw(s, list));
  const cached = cachedProjects();
  if (cached) paint(cached);
  if (tabsEnabled() ? !readTabs().length : currentProject() == null) return;
  if (force || !cached || projectsStale()) loadProjects().then(paint).catch(() => { /* they stay as they were */ });
}

window.addEventListener("keydown", (e) => {
  if (!modKey(e) || e.shiftKey || e.altKey || !/^[1-9]$/.test(e.key) || !tabsEnabled()) return;
  const id = readTabs()[Number(e.key) - 1];
  if (id == null) return;
  e.preventDefault();
  location.hash = hrefOf(id);
});

setInterval(() => {
  if (document.visibilityState === "visible" && document.querySelector(".ptabs:not([hidden])")) refreshTabs(true);
}, REFRESH_MS);
