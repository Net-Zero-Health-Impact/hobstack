import { api } from "./api.js";
import { el } from "./ui.js";

// Project categories: the filter remembered on the Projects page, the list of used categories
// and the Category field with a visible list (the project form, the wizard).

// ALL = all projects; it cannot be a real category
export const ALL = "\u0000all";
const KEY = "hobstack-category";

export function savedCategory() {
  try { return localStorage.getItem(KEY) ?? ALL; } catch { return ALL; }
}

export function saveCategory(value) {
  try { localStorage.setItem(KEY, value); } catch { /* no storage: stays only on the page */ }
}

// loadCategories: the categories used by projects, with their count, sorted by name
export async function loadCategories() {
  try {
    const counts = new Map();
    for (const p of await api("/api/projects")) {
      if (p.category) counts.set(p.category, (counts.get(p.category) || 0) + 1);
    }
    return [...counts].map(([name, count]) => ({ name, count }))
      .sort((a, b) => a.name.localeCompare(b.name, undefined, { sensitivity: "base" }));
  } catch {
    return []; // no suggestions; the field works anyway
  }
}

// categoryInput: the Category field with the list of existing categories, opened on focus and
// filtered as you type; "Create "X"" for a new one. onChange(value) is optional.
export function categoryInput(value, categories, onChange) {
  const input = el("input", {
    type: "text", value, placeholder: "e.g. Work", maxlength: 40, autocomplete: "off",
    role: "combobox", "aria-autocomplete": "list", "aria-expanded": "false",
  });
  const list = el("ul", { class: "combo-list", role: "listbox", hidden: true });
  let items = [];
  let active = -1;

  function open() {
    const q = input.value.trim();
    const ql = q.toLowerCase();
    items = categories.filter((c) => !ql || c.name.toLowerCase().includes(ql))
      .map((c) => ({ value: c.name, label: c.name, count: c.count }));
    if (q && !categories.some((c) => c.name.toLowerCase() === ql)) items.push({ value: q, label: `Create "${q}"`, create: true });
    active = -1;
    draw();
  }
  function draw() {
    list.replaceChildren(...items.map((it, i) => el("li", {
      role: "option", "aria-selected": String(i === active),
      class: "combo-opt" + (i === active ? " active" : "") + (it.create ? " create" : ""),
      // mousedown, not click: before blur, which closes the list
      onmousedown: (e) => { e.preventDefault(); pick(it); },
    }, el("span", {}, it.label), it.count != null ? el("span", { class: "cat-count" }, it.count) : null)));
    list.hidden = !items.length;
    input.setAttribute("aria-expanded", String(!list.hidden));
  }
  function close() {
    list.hidden = true;
    input.setAttribute("aria-expanded", "false");
  }
  function pick(it) {
    input.value = it.value;
    close();
    onChange?.(it.value);
    input.dispatchEvent(new Event("change")); // as on typing: whoever listens to the field learns about the choice
  }

  input.addEventListener("focus", open);
  input.addEventListener("input", () => { open(); onChange?.(input.value); });
  input.addEventListener("blur", close);
  input.addEventListener("keydown", (e) => {
    if (list.hidden) {
      if (e.key === "ArrowDown") { e.preventDefault(); open(); }
      return;
    }
    if (e.key === "ArrowDown") { e.preventDefault(); active = Math.min(items.length - 1, active + 1); draw(); }
    else if (e.key === "ArrowUp") { e.preventDefault(); active = Math.max(0, active - 1); draw(); }
    else if (e.key === "Enter" && active >= 0) { e.preventDefault(); pick(items[active]); }
    else if (e.key === "Escape") { e.preventDefault(); close(); }
  });
  return { el: el("div", { class: "combo" }, input, list), input };
}
