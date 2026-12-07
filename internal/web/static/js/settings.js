import { el, topbar } from "./ui.js";
import { globalCommands } from "./commands.js";
import { accountsSettings } from "./accounts.js";
import { updateSettings } from "./update.js";
import { generalSettings, interfaceSettings, notificationSettings } from "./app-settings.js";

// settingsView: the app's settings, one section at a time, picked from the menu on the left
// (#/settings/<section>; #/settings = General). Switching sections changes the address through
// replaceState (no hashchange, so no page transition) and draws only the new section.
export const SETTINGS_SECTIONS = [
  ["general", "General", generalSettings],
  ["interface", "Interface", interfaceSettings],
  ["notifications", "Notifications", notificationSettings],
  ["accounts", "Claude accounts", accountsSettings],
  ["commands", "Commands", globalCommands],
  ["updates", "Updates", updateSettings],
];

export function settingsView(root, section) {
  const known = (k) => SETTINGS_SECTIONS.some(([key]) => key === k);
  let current = known(section) ? section : "general";
  const pane = el("div", { class: "settings-pane", role: "region", "aria-live": "polite" });
  const links = new Map();
  const nav = el("nav", { class: "settings-nav", "aria-label": "Settings sections" },
    SETTINGS_SECTIONS.map(([key, label]) => {
      const a = el("a", { href: `#/settings/${key}`, class: "settings-link", onclick: (e) => {
        if (e.metaKey || e.ctrlKey || e.shiftKey || e.button) return; // a new tab / window keeps the link
        e.preventDefault();
        show(key, true);
      } }, label);
      links.set(key, a);
      return a;
    }));

  function show(key, push) {
    current = key;
    for (const [k, a] of links) {
      a.classList.toggle("on", k === key);
      if (k === key) a.setAttribute("aria-current", "page"); else a.removeAttribute("aria-current");
    }
    const make = SETTINGS_SECTIONS.find(([k]) => k === key)[2];
    pane.replaceChildren(make());
    if (push) history.replaceState(null, "", key === "general" ? "#/settings" : `#/settings/${key}`);
  }

  root.replaceChildren(
    topbar("settings"),
    el("main", { class: "settings-page" },
      el("h1", {}, "Settings"),
      el("div", { class: "settings-layout" }, nav, pane)));
  show(current, false);
}
