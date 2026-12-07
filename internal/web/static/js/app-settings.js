import { api } from "./api.js";
import { el, toast } from "./ui.js";
import { railEnabled, setRailEnabled } from "./recent-rail.js";
import { tabsEnabled, setTabsEnabled, tabMaxAge, setTabMaxAge } from "./project-tabs.js";
import { TAB_AGES } from "./project-tabs-logic.js";
import { resetOnboarding, maybeShowIntro } from "./onboarding.js";

// app-settings.js: Settings > App: start at login and Quit. HobStack runs without a terminal (on Windows the console
// is hidden), so it is stopped from here; started again, it opens this page.
export function appSettings() {
  const box = el("section", { class: "section app-settings" });
  let st = null;
  let busy = false;

  async function load() {
    try { st = await api("/api/app"); } catch (err) { if (err.status !== 503) toast(err.message); st = null; }
    draw();
  }

  async function setAutostart(on) {
    busy = true; draw();
    try { st = await api("/api/app/autostart", { method: "PUT", body: { enabled: on } }); } catch (err) { toast(err.message); }
    busy = false; draw();
  }

  async function setOpenIn(openIn) {
    busy = true; draw();
    try { st = await api("/api/app/open-in", { method: "PUT", body: { openIn } }); } catch (err) { toast(err.message); }
    busy = false; draw();
  }

  async function setNotify(key, on) {
    busy = true; draw();
    try { st = await api("/api/app/notify", { method: "PUT", body: { [key]: on } }); } catch (err) { toast(err.message); }
    busy = false; draw();
  }

  async function setFloating(on) {
    busy = true; draw();
    try { st = await api("/api/app/floating", { method: "PUT", body: { on } }); } catch (err) { toast(err.message); }
    busy = false; draw();
  }

  // notifyRow: a switch for the system notifications (Settings > App)
  function notifyRow(key, checked, label, hint) {
    return el("label", { class: "check toggle-row" },
      el("input", { type: "checkbox", checked, disabled: busy, onchange: (e) => setNotify(key, e.target.checked) }),
      el("span", { class: "grow" }, el("strong", {}, label), el("span", { class: "hint" }, hint)));
  }

  // openInGroup: "Open HobStack in" App window / Browser (only on macOS / Windows, where the window exists)
  function openInGroup() {
    if (!st.windowSupported && !st.windowReason) return null;
    const off = busy || !st.windowSupported;
    const option = (value, label, hint) => el("label", { class: "check toggle-row" },
      el("input", { type: "radio", name: "open-in", value, checked: st.openIn === value, disabled: off,
        onchange: () => setOpenIn(value) }),
      el("span", { class: "grow" }, el("strong", {}, label), el("span", { class: "hint" }, hint)));
    return el("div", { class: "open-in" },
      el("h3", {}, "Open HobStack in"),
      option("window", "App window", "Its own window, like any other app."),
      option("browser", "Browser", "A tab in your default browser."),
      !st.windowSupported && el("p", { class: "hint" }, `App window is not available: ${st.windowReason}`),
      el("p", { class: "hint" }, "Takes effect the next time you open HobStack."));
  }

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

  function draw() {
    if (!st) { box.replaceChildren(); box.hidden = true; return; }
    box.hidden = false;
    const toggle = el("input", { type: "checkbox", checked: st.autostart, disabled: busy || !st.supported,
      onchange: (e) => setAutostart(e.target.checked) });
    const where = st.os === "windows" ? "Windows" : st.os === "darwin" ? "macOS" : "your desktop";
    // native replaceChildren writes false / null as text ("false" under the title on macOS): we remove them
    box.replaceChildren(...[
      el("h2", {}, "App"),
      el("p", { class: "hint" }, `HobStack runs in the background at ${location.origin}; you can close the terminal and this ${window.hobstackApp ? "window" : "tab"}. Starting it again opens this page.`),
      st.os === "windows" && el("p", { class: "hint" }, "It also sits in the notification area next to the clock: click the H to open it, right-click to quit."),
      el("label", { class: "check toggle-row" }, toggle,
        el("span", { class: "grow" }, el("strong", {}, "Start HobStack when I log in"),
          el("span", { class: "hint" }, `${where} starts it in the background, without opening the browser.`))),
      openInGroup(),
      st.floatingSupported && el("label", { class: "check toggle-row" },
        el("input", { type: "checkbox", checked: !!st.floating, disabled: busy, onchange: (e) => setFloating(e.target.checked) }),
        el("span", { class: "grow" }, el("strong", {}, "Floating button on the desktop"),
          el("span", { class: "hint" }, "A round HobStack button above all windows; click it to open HobStack, drag it to move it."))),
      el("label", { class: "check toggle-row" },
        el("input", { type: "checkbox", checked: tabsEnabled(), onchange: (e) => { setTabsEnabled(e.target.checked); draw(); } }),
        el("span", { class: "grow" }, el("strong", {}, "Project tabs"),
          el("span", { class: "hint" }, "A tab for each project you open, under the top bar; click one to switch. Up to 8."))),
      tabsEnabled() && el("label", { class: "tab-age" },
        el("span", {}, "Close tabs I haven't opened for"),
        el("select", { class: "select-small", value: String(tabMaxAge()), onchange: (e) => setTabMaxAge(Number(e.target.value)) },
          TAB_AGES.map(([ms, label]) => el("option", { value: String(ms) }, label))),
        el("span", { class: "hint" }, "Only weekdays count: tabs do not close over the weekend. The tab you are on never closes.")),
      window.hobstackApp && el("label", { class: "check toggle-row" },
        el("input", { type: "checkbox", checked: railEnabled(), onchange: (e) => setRailEnabled(e.target.checked) }),
        el("span", { class: "grow" }, el("strong", {}, "Recent projects on the side"),
          el("span", { class: "hint" }, "Up to 5 recently opened projects at the left edge of this window; click one to open it."))),
      el("div", { class: "toggle-row tips-row" },
        el("span", { class: "grow" }, el("strong", {}, "Tips"),
          el("span", { class: "hint" }, "The welcome intro and the short note at the top of each page the first time you open it.")),
        el("button", { type: "button", class: "btn small", onclick: () => {
          resetOnboarding();
          toast("Tips will show again", "ok");
          if (location.hash === "#/" || !location.hash) maybeShowIntro(); else location.hash = "#/";
        } }, "Show tips again")),
      el("h3", {}, "Notifications"),
      notifyRow("done", st.notifyDone !== false, "Notify me when a project finishes", "When a project that was working stops for a minute."),
      notifyRow("needs", st.notifyNeeds !== false, "Notify me when something needs me", "New questions, approvals and blocked tasks in Needs you."),
      el("p", { class: "hint" }, "Log: ", el("code", {}, st.logFile)),
      el("div", { class: "upd-actions" },
        el("button", { type: "button", class: "btn small danger", onclick: () => quit(false) }, "Quit HobStack"))].filter(Boolean));
  }

  draw();
  load();
  return box;
}
