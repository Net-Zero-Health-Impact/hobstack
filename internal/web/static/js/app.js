import { api } from "./api.js";
import { toast } from "./ui.js";
import { projectsView, projectFormView } from "./projects.js";
import { workspaceView, parseWorkspaceRoute } from "./workspace.js";
import { setupView } from "./setup.js";
import { newProjectView } from "./new-project.js";
import { newAgentView } from "./new-agent.js";
import { settingsView } from "./settings.js";
import { libraryView, libraryItemView } from "./library.js";
import { mcpAddView } from "./mcp-add.js";
import { skillAddView } from "./skill-add.js";
import { touchRecent } from "./project-switcher.js";
import { focusOmnibox } from "./omnibox.js";
import { updateRail } from "./recent-rail.js";
import { openTab, refreshTabs } from "./project-tabs.js";
import { modKey } from "./code-explorer.js";
import { initUpdates } from "./update.js";
import { initClaudeSetup, claudeChecked } from "./claude-setup.js";
import { initViewing } from "./viewing.js";
import { placeTip, maybeShowIntro } from "./onboarding.js";

// The app used to be called foreman: the saved preferences ("foreman-drawer", "foreman-category"...) move once
// to the new "hobstack-..." keys, so the panels' state and the filters are not lost.
try {
  for (const key of Object.keys(localStorage)) {
    if (!key.startsWith("foreman-")) continue;
    const next = "hobstack-" + key.slice("foreman-".length);
    if (localStorage.getItem(next) === null) localStorage.setItem(next, localStorage.getItem(key));
    localStorage.removeItem(key);
  }
} catch { /* no localStorage: nothing to move */ }

// In the app's own window (window.hobstackApp, set by the window when it creates the page) there is no downloads bar in the
// browser: a download link in HobStack is saved through the server into Downloads, with "Show in Finder".
if (window.hobstackApp) {
  document.addEventListener("click", async (e) => {
    const a = e.target instanceof Element ? e.target.closest("a[download]") : null;
    if (!a) return;
    const url = new URL(a.href, location.href);
    if (url.origin !== location.origin || !url.pathname.startsWith("/api/")) return;
    e.preventDefault();
    const name = a.getAttribute("download") || decodeURIComponent(url.pathname.split("/").pop());
    try {
      const { path } = await api("/api/app/download", { method: "POST", body: { url: url.pathname + url.search, name } });
      const where = window.hobstackApp.platform === "windows" ? "Show in Explorer" : "Show in Finder";
      toast(`Saved to Downloads: ${path.split(/[\\/]/).pop()}`, "ok", {
        label: where,
        onClick: () => api("/api/app/reveal", { method: "POST", body: { path } }).catch((err) => toast(err.message)),
      });
    } catch (err) { toast(err.message); }
  }, true);
}

// Routes in the hash: #/, #/new, #/setup, #/setup/<id>, #/setup/folder/<project>/<folder>, #/p/3/edit and the project page with tabs:
// #/p/3/tasks, #/p/3/team, #/p/3/team/7, #/p/3/files, #/library/tools|skills|mcp, #/library/mcp/add[?project=<id>],
// #/library/skill/add[?project=<id>[&q=<search>]], #/library/item/<id>.
// Each view receives the element it draws into and may return a
// cleanup function (closes streams, stops timers) or an object
// { cleanup, update }. When the new route has the same key (same project),
// we call update instead of redrawing everything: the chat and the streams stay open.
// safeDecode: a broken %xx in the hash stays as the text there
function safeDecode(s) { try { return decodeURIComponent(s); } catch { return s; } }

const routes = [
  { pattern: /^#\/?$/, view: (root) => projectsView(root) },
  { pattern: /^#\/setup\/folder\/(\d+)\/(\d+)$/, view: (root, m) => setupView(root, null, { projectId: Number(m[1]), folderId: Number(m[2]) }) },
  { pattern: /^#\/setup(?:\/([0-9a-f]+))?$/, view: (root, m) => setupView(root, m[1] || null) },
  { pattern: /^#\/library\/mcp\/add(?:\?project=(\d+))?$/, view: (root, m) => mcpAddView(root, m[1] ? Number(m[1]) : null) },
  { pattern: /^#\/library\/skill\/add(?:\?project=(\d+)(?:&q=([^&]*))?)?$/, view: (root, m) => skillAddView(root, m[1] ? Number(m[1]) : null, m[2] ? safeDecode(m[2]) : "") },
  { pattern: /^#\/library\/(tools|skills|mcp)$/, view: (root, m) => libraryView(root, m[1]) },
  { pattern: /^#\/library\/item\/(\d+)(?:\?tab=(\w+))?$/, view: (root, m) => libraryItemView(root, Number(m[1]), m[2]) },
  { pattern: /^#\/library\/?$/, view: () => { location.hash = "#/library/tools"; } },
  { pattern: /^#\/settings(?:\/(\w+))?\/?$/, view: (root, m) => settingsView(root, m[1]) },
  { pattern: /^#\/new$/, view: (root) => newProjectView(root) },
  { pattern: /^#\/p\/(\d+)\/edit(?:\?tab=(\w+))?$/, view: (root, m) => projectFormView(root, Number(m[1]), m[2]) },
  { pattern: /^#\/p\/(\d+)\/agents\/new(?:\?parent=(\d+))?$/, view: (root, m) => newAgentView(root, Number(m[1]), m[2] ? Number(m[2]) : null) },
  {
    pattern: /^#\/p\/(\d+)(\/.*)?$/,
    key: (m) => "p:" + m[1],
    view: (root, m) => workspaceView(root, Number(m[1]), parseWorkspaceRoute(m[2])),
    update: (current, m) => current.update(parseWorkspaceRoute(m[2])),
  },
];

let current = null; // { key, cleanup, update, route }
let seq = 0; // the current route's number: a slow view must not break the new route

async function route() {
  const hash = location.hash || "#/";
  const found = routes.map((r) => ({ r, m: hash.match(r.pattern) })).find((x) => x.m);
  if (!found) {
    location.hash = "#/";
    return;
  }
  const { r, m } = found;
  const inProject = hash.match(/^#\/p\/(\d+)/);
  if (inProject) touchRecent(Number(inProject[1])); // the order in the project switcher
  if (inProject) openTab(Number(inProject[1]), hash); else refreshTabs(); // the project tabs
  updateRail(); // own window: the recent projects on the left
  updateTitle(hash);
  const key = r.key ? r.key(m) : null;
  if (key && current && current.key === key && current.update) {
    current.update(m);
    placeTip(document.getElementById("view").lastElementChild, hash); // the section's tip (a project's sections share the box)
    return;
  }

  if (current?.cleanup) current.cleanup();
  current = null;
  const root = document.getElementById("view");
  const my = ++seq;
  const box = document.createElement("div"); // a new container for each route
  // The old page stays on screen (dimmed) until the new one is ready, drawn hidden underneath: a big project
  // (MBs of tasks) would otherwise leave the screen empty. Then the new one comes in with a short fade (see reveal).
  for (const c of [...root.children]) if (c.classList.contains("view-pending")) c.remove(); // a route not drawn yet
  const old = root.firstElementChild;
  box.className = "view-enter";
  if (old) {
    box.classList.add("view-pending");
    old.classList.add("view-leaving");
    root.append(box);
  } else {
    root.replaceChildren(box);
  }
  routeLoading(true);
  let shown = false;
  const reveal = () => {
    if (shown || my !== seq) return;
    shown = true;
    for (const c of [...root.children]) if (c !== box) c.remove();
    box.classList.remove("view-pending");
    window.scrollTo(0, 0); // as before, when the empty page brought the scroll to the top
    routeLoading(false);
    setTimeout(() => box.classList.remove("view-enter"), 400); // what is added later no longer flashes
  };
  setTimeout(reveal, 2500); // a view that waits long (network) does not hold the old page forever
  try {
    const res = await r.view(box, m);
    reveal();
    if (my === seq) { placeTip(box, hash); claudeChecked.then(maybeShowIntro); } // the page's first-visit tip; the intro on the first start
    const cleanup = typeof res === "function" ? res : res?.cleanup;
    if (my !== seq) {
      if (cleanup) cleanup(); // the route changed in the meantime: we clean up immediately
      return;
    }
    current = {
      key,
      cleanup: cleanup || null,
      update: res?.update && r.update ? (mm) => r.update(res, mm) : null,
    };
  } catch (err) {
    reveal();
    toast(err.message);
  }
}

// routeLoading: the thin progress bar on top, only if the new page is late by more than 120 ms
let loadingTimer = null;
const loadingBar = document.createElement("div");
loadingBar.className = "route-progress";
loadingBar.setAttribute("aria-hidden", "true");
document.body.append(loadingBar);
function routeLoading(on) {
  clearTimeout(loadingTimer);
  if (on) loadingTimer = setTimeout(() => loadingBar.classList.add("on"), 120);
  else loadingBar.classList.remove("on");
}

window.addEventListener("hashchange", route);
initViewing();

// Cmd/Ctrl+K on any page: the shared search / ask field in the top bar (omnibox.js). On window, in capture, registered
// before the modals: it works over the code explorer or the task modal too (the bar rises above them while focused).
window.addEventListener("keydown", (e) => {
  if (modKey(e) && !e.shiftKey && !e.altKey && e.key.toLowerCase() === "k") {
    e.preventDefault();
    e.stopImmediatePropagation();
    focusOmnibox();
  }
}, true);

// The browser tab's title: with many tabs open, the project name comes first
// ("Probe · Stats — HobStack"), then the section. The project names sit in a small cache;
// on every entry to a project they are reread (it may have been renamed), but the title is set immediately from the cache.
let appTitle = "HobStack";
const projectNames = new Map(); // id -> name
let titleSeq = 0;

function sectionOf(hash) {
  if (/^#\/?$/.test(hash)) return "Projects";
  if (hash.startsWith("#/setup")) return "Set up with AI";
  if (hash.startsWith("#/library")) return "Library";
  if (hash.startsWith("#/settings")) return "Settings";
  if (hash === "#/new") return "New project";
  const m = hash.match(/^#\/p\/\d+(\/.*)?$/);
  if (!m) return "";
  if (/^\/edit/.test(m[1] || "")) return "Edit";
  if (/^\/agents\/new/.test(m[1] || "")) return "New agent";
  const tab = parseWorkspaceRoute(m[1]).tab;
  return tab.charAt(0).toUpperCase() + tab.slice(1);
}

function setTitle(parts) {
  document.title = [parts.filter(Boolean).join(" · "), appTitle].filter(Boolean).join(" — ");
}

function updateTitle(hash) {
  const my = ++titleSeq;
  const section = sectionOf(hash);
  const p = hash.match(/^#\/p\/(\d+)/);
  if (!p) {
    setTitle([section]);
    return;
  }
  const id = Number(p[1]);
  setTitle([projectNames.get(id), section]);
  api(`/api/projects/${id}`).then((proj) => {
    projectNames.set(id, proj.name);
    if (my === titleSeq) setTitle([proj.name, section]); // only if we are still on this route
  }).catch(() => {});
}

api("/api/info").then(({ name }) => {
  appTitle = name.charAt(0).toUpperCase() + name.slice(1);
  updateTitle(location.hash || "#/");
}).catch(() => {});

// the update badge in the top bar (before the first draw, so topbar picks it up)
initUpdates();
// Claude Code missing or not logged in: the start page over the app
initClaudeSetup();

// the first draw at the end: route() uses the title state above (the lets must already be initialized)
route();
