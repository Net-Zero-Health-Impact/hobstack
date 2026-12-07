import { api } from "./api.js";
import { el, toast, setTopbarExtra } from "./ui.js";
import { renderMarkdown } from "./md.js";
import { settingRow, toggle, sectionHead } from "./app-settings.js";

// update.js: the HobStack versions from GitHub Releases. When a new version exists, on entering the app
// a window appears with the version and its notes (Update and restart / Later / Skip this version); the badge in
// the top bar and Settings > Updates stay afterwards. With "Update automatically" (Settings > Updates, on the
// server) the window does not open: HobStack installs it by itself once no agent has worked for a while.
// After a restart the page reloads itself when the server answers with another version.

const OLD_SKIP_KEY = "hobstack-skip-version";  // localStorage: the skipped version before it moved to the server (app.json)
const AUTO_SEEN_KEY = "hobstack-auto-updated-seen"; // localStorage: the automatic update already announced (its "to")
const LATER_KEY = "hobstack-later-version";    // sessionStorage: "Later" until the next session
const UPDATING_KEY = "hobstack-updating-to";   // localStorage: the installed version, for the message after the restart

let status = null;      // last GET /api/update; null = we do not know yet (or the update is not available)
let timer = 0;
let lost = false;       // the server does not answer (it is restarting)
let startedFrom = "";   // the version from before the update, to know when the new one is running
let overlay = null;     // the open window
let autoShown = false;  // the window opened by itself once on this page
let checking = false;
const listeners = new Set(); // who redraws on every new state (badges, Settings, the window)

const BUSY = ["updating", "waiting", "restarting"];
function busy(s) { return !!s && BUSY.includes(s.state); }

function store(kind) { try { return kind === "session" ? sessionStorage : localStorage; } catch { return null; } }
function getKey(kind, key) { try { return store(kind)?.getItem(key) || ""; } catch { return ""; } }
function setKey(kind, key, value) { try { value ? store(kind)?.setItem(key, value) : store(kind)?.removeItem(key); } catch { /* no storage */ } }

function ago(iso) {
  const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
  if (s < 3600) return `${Math.max(1, Math.round(s / 60))} min ago`;
  if (s < 86400) return `${Math.round(s / 3600)}h ago`;
  return `${Math.round(s / 86400)}d ago`;
}
function day(iso) { return new Date(iso).toLocaleDateString("en-GB", { day: "numeric", month: "short", year: "numeric" }); }
function vname(v) { return v === "dev" ? "a development build" : `v${v}`; }

// // fill: replaceChildren without the holes from conditions (replaceChildren would write null as text)
function fill(box, ...children) { box.replaceChildren(...children.filter((c) => c != null && c !== false && c !== "")); }

function changed() { for (const fn of [...listeners]) fn(); }

// // poll: often while an update runs, the server restarts or the first check (at startup) has not finished; otherwise every 10 minutes
function schedule() {
  clearTimeout(timer);
  const firstCheck = status && !status.checkedAt && !status.checkError;
  timer = setTimeout(load, busy(status) || lost || checking || firstCheck || (status && status.checking) ? 1500 : 10 * 60 * 1000);
}

async function load() {
  try {
    const s = await api("/api/update");
    // the server is back after a restart (ours, an automatic update or one started from another page):
    // the new page comes with the new version's JS
    if (lost || (startedFrom && s.current !== startedFrom) || (status && s.current !== status.current)) {
      location.reload();
      return;
    }
    status = s;
    migrateSkip();
  } catch (err) {
    if (!err.status && (startedFrom || busy(status))) lost = true; // the server does not answer: it is restarting
    else if (err.status === 503) status = null;
  }
  afterUpdate();
  maybeAutoOpen();
  changed();
  schedule();
}

// // the message after the restart: the started version is the installed one
function afterUpdate() {
  if (!status) return;
  const to = getKey("local", UPDATING_KEY);
  if (to) {
    setKey("local", UPDATING_KEY, "");
    if (status.current === to) toast(`HobStack updated to v${to}`, "ok");
  }
  // an automatic update: announced once, on the first page that sees the new version running
  const a = status.autoUpdated;
  if (a && a.to === status.current && getKey("local", AUTO_SEEN_KEY) !== a.to) {
    setKey("local", AUTO_SEEN_KEY, a.to);
    if (Date.now() - new Date(a.at).getTime() < 24 * 3600 * 1000) toast(`HobStack updated itself to v${a.to}`, "ok");
  }
}

// migrateSkip: "Skip this version" used to live in this browser; it moves once to the server, where the
// automatic update sees it too
let migrated = false;
function migrateSkip() {
  if (migrated || !status) return;
  migrated = true;
  const old = getKey("local", OLD_SKIP_KEY);
  if (!old) return;
  setKey("local", OLD_SKIP_KEY, "");
  if (!status.skipped) setSkip(old, true);
}

// setSkip: PUT /api/update/skip ("" = skip nothing)
async function setSkip(version, quiet) {
  try { status = await api("/api/update/skip", { method: "PUT", body: { version } }); }
  catch (err) { if (!quiet) toast(err.message); }
  changed();
}

async function setAuto(on) {
  try { status = await api("/api/update/auto", { method: "PUT", body: { on } }); }
  catch (err) { toast(err.message); }
  changed();
}

// // the window opens by itself once per page, for a new version that was not skipped and without "Later" in this session
function maybeAutoOpen() {
  const s = status;
  if (autoShown || overlay || !s || !s.available || busy(s)) return;
  if (document.querySelector(".intro-overlay")) return; // the first-start intro is open: the badge stays, the window waits for the next page
  if (s.autoUpdate) return; // it installs by itself; the badge says it is coming
  if (s.skipped === s.latest || getKey("session", LATER_KEY) === s.latest) return;
  autoShown = true;
  openUpdate();
}

async function act(path) {
  try {
    const before = status && status.current;
    status = await api(path, { method: "POST" });
    if (path === "/api/update") {
      startedFrom = before || "?";
      setKey("local", UPDATING_KEY, status.target || "");
    }
  } catch (err) {
    toast(err.message);
  }
  changed();
  schedule();
}

async function checkNow() {
  checking = true; changed();
  try { status = await api("/api/update/check", { method: "POST" }); } catch (err) { toast(err.message); }
  checking = false;
  changed();
  schedule();
}

// // label: the top bar badge text; "" = nothing to show
function label(s) {
  if (lost) return "Restarting…";
  if (!s) return "";
  switch (s.state) {
    case "updating": return s.step ? `${s.step}…` : "Updating…";
    case "waiting": return s.auto ? `v${s.target} installs when idle` : `Waiting for ${s.waiting} agent${s.waiting === 1 ? "" : "s"}`;
    case "restarting": return "Restarting…";
    case "failed": return "Update failed";
    case "installed": return "Restart to update";
  }
  if (!s.available || s.skipped === s.latest) return "";
  return s.autoUpdate ? `v${s.latest} installs when idle` : `v${s.latest} available`;
}

// // badge: the top bar badge; it removes itself from listeners when the bar leaves the page
function badge() {
  const b = el("button", { type: "button", class: "upd-badge", hidden: true, onclick: openUpdate });
  const draw = () => {
    if (!b.isConnected && b.dataset.drawn) { listeners.delete(draw); return; }
    b.dataset.drawn = "1";
    const text = label(status);
    b.hidden = !text;
    b.textContent = text;
    b.classList.toggle("bad", !!status && status.state === "failed");
    b.classList.toggle("busy", lost || busy(status));
    b.title = text ? "HobStack update" : "";
  };
  listeners.add(draw);
  draw();
  return b;
}

// // progress: the state of the running update or of one that ended badly
function progress(s) {
  const parts = [];
  if (lost || s.state === "restarting") parts.push(el("p", { class: "upd-step" }, "Restarting… the page reloads by itself."));
  else if (s.state === "updating") parts.push(el("p", { class: "upd-step" }, `${s.step || "Updating"}…`));
  else if (s.state === "waiting") parts.push(el("p", { class: "upd-step" }, s.auto
    ? `v${s.target} is installed. HobStack restarts at a moment when no agent is running (${s.waiting} running now); agents keep working meanwhile.`
    : `v${s.target} is installed. Waiting for ${s.waiting} running agent${s.waiting === 1 ? "" : "s"} to finish; no new runs start meanwhile.`));
  if ((s.state === "failed" || s.state === "installed") && s.error) {
    parts.push(el("pre", { class: s.state === "failed" ? "upd-error" : "upd-note" }, s.error));
  }
  return parts;
}

// // actions: the main buttons (Update / Restart now / Cancel restart)
function mainAction(s) {
  if (s.state === "waiting") {
    return el("button", { type: "button", class: "btn small", onclick: () => act("/api/update/cancel") }, "Cancel restart");
  }
  const offer = s.available || s.state === "installed" || (s.dev && s.latest);
  if (!offer || !s.canUpdate) return null;
  const text = s.state === "installed" ? "Restart now" : s.dev ? `Install v${s.latest}` : "Update and restart";
  return el("button", { type: "button", class: "btn small primary", disabled: busy(s) || lost, onclick: () => act("/api/update") }, text);
}

// // openUpdate: the window with the new version and its notes
export function openUpdate() {
  if (overlay) return;
  const box = el("div", { class: "upd-box", role: "dialog", "aria-modal": "true", "aria-label": "HobStack update" });
  overlay = el("div", { class: "upd-overlay", onclick: (e) => { if (e.target === overlay) later(); } }, box);
  const onKey = (e) => { if (e.key === "Escape" && !e.target?.closest?.(".omni")) { e.stopPropagation(); later(); } };
  function close() {
    listeners.delete(draw);
    document.removeEventListener("keydown", onKey, true);
    overlay.remove();
    overlay = null;
  }
  // Later: it no longer appears by itself in this session (the badge stays)
  function later() {
    if (status && status.available && !busy(status)) setKey("session", LATER_KEY, status.latest);
    close();
  }
  function skip() {
    setSkip(status.latest);
    close();
  }
  function draw() {
    const s = status;
    if (!s) { box.replaceChildren(el("p", { class: "hint" }, lost ? "HobStack is restarting…" : "Loading…")); return; }
    const title = s.available || (s.dev && s.latest) ? `HobStack v${s.latest} is available` : s.state === "idle" ? "HobStack is up to date" : "HobStack update";
    const meta = [`You have ${vname(s.current)}`];
    if (s.published) meta.push(`released ${day(s.published)}`);
    const showNotes = !!s.latest;
    const working = busy(s) || lost;
    fill(box,
      el("div", { class: "upd-head" },
        el("h2", {}, title),
        el("button", { type: "button", class: "btn small ghost", "aria-label": "Close", onclick: later }, "✕")),
      el("p", { class: "hint" }, meta.join(" · "), s.url ? [" · ", el("a", { href: s.url, target: "_blank", rel: "noopener" }, "Release on GitHub")] : null),
      showNotes && s.notes ? el("div", { class: "upd-notes" }, renderMarkdown(s.notes)) : null,
      !s.canUpdate && s.reason ? el("p", { class: "upd-error" }, s.reason) : null,
      ...progress(s),
      el("div", { class: "upd-actions" },
        mainAction(s),
        !working && s.available && s.state === "idle" && el("button", { type: "button", class: "btn small", onclick: later }, "Later"),
        !working && s.available && s.state === "idle" && s.skipped !== s.latest && el("button", { type: "button", class: "btn small ghost", onclick: skip }, "Skip this version")),
      !working && s.canUpdate && (s.available || s.dev) && el("p", { class: "hint" },
        "HobStack downloads the new version, checks it and keeps the old binary as hobstack.prev. Then it waits for running agents " +
        "to finish, backs up the database to ~/.hobstack/backups and restarts."));
  }
  listeners.add(draw);
  document.addEventListener("keydown", onKey, true);
  draw();
  document.body.append(overlay);
  box.querySelector(".btn.primary, button")?.focus();
}

// // updateSettings: Settings > Updates: the running version, the latest release and "Update automatically"
export function updateSettings() {
  const box = el("section", { class: "section set-section upd-settings" });
  const draw = () => {
    if (!box.isConnected && box.dataset.drawn) { listeners.delete(draw); return; }
    box.dataset.drawn = "1";
    const s = status;
    if (!s) { fill(box, ...sectionHead("Updates"), el("p", { class: "hint" }, lost ? "HobStack is restarting…" : "Loading…")); return; }
    const running = s.dev
      ? ["Development build", s.revision ? [" ", el("code", {}, s.revision)] : null]
      : ["HobStack ", el("code", {}, `v${s.current}`)];
    const line = [];
    if (s.latest) line.push(`Latest release v${s.latest}${s.published ? `, ${day(s.published)}` : ""}`);
    else if (s.checkedAt) line.push("No releases published yet");
    if (s.checkedAt) line.push(`checked ${ago(s.checkedAt)}`);
    let verdict = null;
    if (s.available && s.skipped === s.latest) verdict = el("span", { class: "upd-skipped" }, `v${s.latest} skipped`);
    else if (s.available) verdict = el("span", { class: "upd-new" }, `v${s.latest} is available`);
    else if (s.latest && !s.dev && s.state === "idle") verdict = el("span", { class: "upd-ok" }, "Up to date");
    const a = s.autoUpdated;
    const autoHint = !s.autoSupported
      ? "Only release versions update themselves; this is a local build."
      : "When a new version is out and no agent has worked for 5 minutes, HobStack installs it, backs up the database and restarts. The page reloads by itself.";
    fill(box,
      ...sectionHead("Updates", "New versions come from GitHub Releases. HobStack checks once an hour."),
      el("div", { class: "upd-card" },
        el("div", { class: "upd-card-main" },
          el("div", { class: "upd-version" }, running, verdict ? [" ", verdict] : null),
          line.length ? el("p", { class: "hint" }, line.join(" · ")) : null,
          s.dev ? el("p", { class: "hint" }, "Built without a version, so it does not offer updates by itself.") : null,
          a && a.to === s.current ? el("p", { class: "hint" }, `Updated automatically from v${a.from} on ${day(a.at)}.`) : null),
        el("div", { class: "upd-actions" },
          mainAction(s),
          el("button", { type: "button", class: "btn small", disabled: checking || busy(s) || lost, onclick: checkNow }, checking ? "Checking…" : "Check now"),
          s.latest && s.notes && el("button", { type: "button", class: "btn small ghost", onclick: openUpdate }, "Release notes"))),
      s.checkError ? el("p", { class: "upd-error" }, `Check failed: ${s.checkError}`) : null,
      s.latest && !s.canUpdate && s.reason ? el("p", { class: "hint" }, s.reason) : null,
      ...progress(s),
      el("div", { class: "set-group" },
        settingRow("Update automatically", autoHint,
          toggle(!!s.autoUpdate, "Update automatically", setAuto, !s.autoSupported && !s.autoUpdate), { off: !s.autoSupported }),
        s.skipped ? settingRow("Skipped version", `v${s.skipped} is not offered${s.autoUpdate ? " or installed automatically" : ""}; newer releases are.`,
          el("button", { type: "button", class: "btn small", onclick: () => setSkip("") }, "Don't skip")) : null));
  };
  listeners.add(draw);
  draw();
  return box;
}

// // started once from app.js
export function initUpdates() {
  setTopbarExtra(badge);
  load();
}
