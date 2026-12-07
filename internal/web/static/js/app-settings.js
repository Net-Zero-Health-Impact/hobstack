import { api } from "./api.js";
import { el, toast } from "./ui.js";
import { railEnabled, setRailEnabled } from "./recent-rail.js";
import { tabsEnabled, setTabsEnabled, tabMaxAge, setTabMaxAge } from "./project-tabs.js";
import { TAB_AGES } from "./project-tabs-logic.js";
import { resetOnboarding, maybeShowIntro } from "./onboarding.js";

// app-settings.js: the app's own settings, one section each in Settings: General (start at login, window,
// floating button, quit), Interface (tabs, recent projects, tips) and Notifications. HobStack runs without a
// terminal (on Windows the console is hidden), so it is stopped from General; started again, it opens the UI.

// fill: replaceChildren without the holes from conditions (native replaceChildren writes false / null as text)
function fill(box, ...children) { box.replaceChildren(...children.flat().filter((c) => c != null && c !== false && c !== "")); }

// settingRow: one setting: the title and its explanation on the left, the control on the right
// off: the setting cannot be used here (greyed); nested: it belongs to the row above (indented)
export function settingRow(title, hint, control, { off = false, nested = false } = {}) {
  return el("div", { class: "set-row" + (off ? " off" : "") + (nested ? " nested" : "") },
    el("div", { class: "set-text" }, el("strong", {}, title), hint ? el("span", { class: "hint" }, hint) : null),
    control ? el("div", { class: "set-control" }, control) : null);
}

// toggle: an on/off switch; label is read by screen readers (the visible title is in the row)
export function toggle(checked, label, onchange, disabled = false) {
  return el("label", { class: "set-switch" },
    el("input", { type: "checkbox", class: "switch-input", checked, disabled, "aria-label": label,
      onchange: (e) => onchange(e.target.checked) }),
    el("span", { class: "switch-track", "aria-hidden": "true" }));
}

// sectionHead: the title and the line under it, the same in every section
export function sectionHead(title, text) {
  return [el("h2", {}, title), text ? el("p", { class: "hint set-lead" }, text) : null];
}

// appState: GET /api/app, shared by the three sections; the PUTs return the new state
function appState(draw) {
  const s = { st: null, busy: false };
  s.load = async () => {
    try { s.st = await api("/api/app"); } catch (err) { if (err.status !== 503) toast(err.message); s.st = null; }
    draw();
  };
  s.put = async (path, body) => {
    s.busy = true; draw();
    try { s.st = await api(path, { method: "PUT", body }); } catch (err) { toast(err.message); }
    s.busy = false; draw();
  };
  return s;
}

// generalSettings: Settings > General
export function generalSettings() {
  const box = el("section", { class: "section set-section" });
  const s = appState(draw);

  async function quit(force) {
    try {
      await api("/api/app/quit", { method: "POST", body: { force } });
    } catch (err) {
      if (err.status === 409 && err.data && err.data.running) {
        const n = err.data.running;
        if (confirm(`${n} agent${n === 1 ? " is" : "s are"} working right now. Quit anyway? Their tasks go back to Queued and continue the next time HobStack starts.`)) quit(true);
        return;
      }
      toast(err.message);
      return;
    }
    document.body.replaceChildren(el("main", { class: "app-stopped" },
      el("div", { class: "logo", "aria-hidden": "true" }, "H"),
      el("h1", {}, "HobStack stopped"),
      el("p", { class: "hint" }, "Start it again to continue; this page opens by itself.")));
  }

  // openIn: App window / Browser as a two-button switch (only where the window exists)
  function openIn(st) {
    if (!st.windowSupported && !st.windowReason) return null;
    const off = s.busy || !st.windowSupported;
    const opt = (value, label) => el("button", { type: "button", class: "seg-btn" + (st.openIn === value ? " active" : ""),
      "aria-pressed": String(st.openIn === value), disabled: off,
      onclick: () => { if (st.openIn !== value) s.put("/api/app/open-in", { openIn: value }); } }, label);
    return settingRow("Open HobStack in",
      st.windowSupported ? "Its own window, like any other app, or a tab in your default browser. Takes effect the next time you open HobStack."
        : `App window is not available: ${st.windowReason}`,
      el("div", { class: "cmd-seg", role: "group", "aria-label": "Open HobStack in" }, opt("window", "App window"), opt("browser", "Browser")),
      { off: !st.windowSupported });
  }

  function draw() {
    const st = s.st;
    if (!st) { fill(box, sectionHead("General"), el("p", { class: "hint" }, "Loading…")); return; }
    const where = st.os === "windows" ? "Windows" : st.os === "darwin" ? "macOS" : "Your desktop";
    const shown = window.hobstackApp ? "window" : "tab";
    fill(box,
      sectionHead("General", `HobStack runs in the background at ${location.origin}; you can close the terminal and this ${shown}. Starting it again opens it.`),
      el("div", { class: "set-group" },
        settingRow("Start HobStack when I log in", `${where} starts it in the background, without opening it.`,
          toggle(st.autostart, "Start HobStack when I log in", (on) => s.put("/api/app/autostart", { enabled: on }), s.busy || !st.supported),
          { off: !st.supported }),
        openIn(st),
        st.floatingSupported && settingRow("Floating button on the desktop",
          "A round HobStack button above all windows; click it to open HobStack, drag it to move it.",
          toggle(!!st.floating, "Floating button on the desktop", (on) => s.put("/api/app/floating", { on }), s.busy)),
        st.os === "windows" && settingRow("Notification area", "HobStack also sits next to the clock: click the H to open it, right-click to quit.", null)),
      el("h3", { class: "set-sub" }, "Stop"),
      el("div", { class: "set-group" },
        settingRow("Quit HobStack", "Stops the app and every agent. Tasks in progress go back to Queued and continue the next time HobStack starts.",
          el("button", { type: "button", class: "btn small danger", onclick: () => quit(false) }, "Quit")),
        settingRow("Log", el("code", { class: "set-path" }, st.logFile), null)));
  }

  draw();
  s.load();
  return box;
}

// interfaceSettings: Settings > Interface (all in this browser's localStorage)
export function interfaceSettings() {
  const box = el("section", { class: "section set-section" });
  function draw() {
    const tabs = tabsEnabled();
    fill(box,
      sectionHead("Interface", "How HobStack looks on this computer."),
      el("div", { class: "set-group" },
        settingRow("Project tabs", "A tab for each project you open, under the top bar; click one to switch. Up to 8.",
          toggle(tabs, "Project tabs", (on) => { setTabsEnabled(on); draw(); })),
        tabs && settingRow("Close tabs I haven't opened for",
          "Only weekdays count: tabs do not close over the weekend. The tab you are on never closes.",
          el("select", { class: "select-small", value: String(tabMaxAge()), "aria-label": "Close tabs I haven't opened for",
            onchange: (e) => setTabMaxAge(Number(e.target.value)) },
          TAB_AGES.map(([ms, label]) => el("option", { value: String(ms) }, label))), { nested: true }),
        window.hobstackApp && settingRow("Recent projects on the side",
          "Up to 5 recently opened projects at the left edge of this window; click one to open it.",
          toggle(railEnabled(), "Recent projects on the side", (on) => setRailEnabled(on))),
        settingRow("Tips", "The welcome intro and the short note at the top of each page the first time you open it.",
          el("button", { type: "button", class: "btn small", onclick: () => {
            resetOnboarding();
            toast("Tips will show again", "ok");
            if (location.hash === "#/" || !location.hash) maybeShowIntro(); else location.hash = "#/";
          } }, "Show tips again"))));
  }
  draw();
  return box;
}

// notificationSettings: Settings > Notifications (system notifications; app.json)
export function notificationSettings() {
  const box = el("section", { class: "section set-section" });
  const s = appState(draw);
  function draw() {
    const st = s.st;
    if (!st) { fill(box, sectionHead("Notifications"), el("p", { class: "hint" }, "Loading…")); return; }
    const row = (key, checked, title, hint) => settingRow(title, hint,
      toggle(checked, title, (on) => s.put("/api/app/notify", { [key]: on }), s.busy));
    fill(box,
      sectionHead("Notifications", "System notifications while you are not looking at the project. A project can turn them off in its Instructions."),
      el("div", { class: "set-group" },
        row("done", st.notifyDone !== false, "When a project finishes", "A project that was working has stopped for a minute."),
        row("needs", st.notifyNeeds !== false, "When something needs me", "New questions, approvals and blocked tasks in Needs you.")));
  }
  draw();
  s.load();
  return box;
}
