import { el } from "./ui.js";

// The word before the cursor, if it is a started mention: "@" at the start or after a space,
// then anything without spaces. Returns { start, query } or null.
export function mentionAt(text, caret) {
  const before = text.slice(0, caret);
  const m = /(^|\s)@([^\s@]*)$/.exec(before);
  if (!m) return null;
  return { start: caret - m[2].length - 1, query: m[2] };
}

// The skill started at the start of the message: "/" as the first character and the cursor still in the first word.
// Returns { start: 0, query } or null (a "/" in the middle of the text, e.g. a path, does not count).
export function slashAt(text, caret) {
  const m = /^\/(\S*)$/.exec(text.slice(0, caret));
  return m ? { start: 0, query: m[1] } : null;
}

// attachPicker: the suggestion list above a textarea, shared by "@" (files) and "/" (skills).
// - find(text, caret) -> { start, query } | null: the token under the cursor
// - search(query) -> Promise<item[]>; insert(item) -> the text put in place of the token
// - row(item) -> the row's nodes; empty(query) -> the text when there is nothing
// - label: the list's aria-label; idPrefix: the rows' ids (two lists in the same composer)
// Arrows / Enter / Tab pick, Esc closes. Returns { close() }.
function attachPicker(input, anchor, { find, search, insert, row, empty, label, idPrefix }) {
  const list = el("ul", { class: "mention-list", role: "listbox", hidden: true, "aria-label": label });
  anchor.append(list);
  let items = [];   // the shown results
  let active = 0;   // the selected row
  let token = null; // the current token { start, query }
  let seq = 0;      // last request: an old answer does not overwrite a new one
  let timer = null;

  function close() {
    list.hidden = true;
    list.replaceChildren();
    items = [];
    token = null;
    clearTimeout(timer);
    input.removeAttribute("aria-activedescendant");
  }

  function update() {
    const t = find(input.value, input.selectionStart ?? input.value.length);
    if (!t) { close(); return; }
    token = t;
    clearTimeout(timer);
    timer = setTimeout(async () => {
      const my = ++seq;
      let res = [];
      try { res = await search(t.query); } catch { res = []; }
      if (my !== seq || !token) return;
      items = res;
      active = 0;
      render();
    }, 120);
  }

  function render() {
    if (!items.length) {
      list.replaceChildren(el("li", { class: "mention-empty" }, empty(token.query)));
      list.hidden = false;
      return;
    }
    list.replaceChildren(...items.map((it, i) => el("li", {
      id: `${idPrefix}-${i}`, role: "option", class: "mention-item" + (i === active ? " active" : ""),
      "aria-selected": String(i === active),
      // mousedown, not click: the textarea does not lose focus
      onmousedown: (e) => { e.preventDefault(); pick(i); },
    }, ...row(it))));
    list.hidden = false;
    input.setAttribute("aria-activedescendant", `${idPrefix}-${active}`);
    list.children[active]?.scrollIntoView({ block: "nearest" });
  }

  function pick(i) {
    const it = items[i];
    if (!it || !token) return;
    const caret = input.selectionStart ?? input.value.length;
    const text = insert(it);
    input.value = input.value.slice(0, token.start) + text + input.value.slice(caret);
    const pos = token.start + text.length;
    input.setSelectionRange(pos, pos);
    close();
    input.dispatchEvent(new Event("input", { bubbles: true })); // the textarea's height, the draft
    input.focus();
  }

  // capture: runs before the Enter that sends the message
  input.addEventListener("keydown", (e) => {
    if (list.hidden || !items.length) {
      if (e.key === "Escape" && !list.hidden) { e.preventDefault(); close(); }
      return;
    }
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      active = (active + (e.key === "ArrowDown" ? 1 : items.length - 1)) % items.length;
      render();
    } else if (e.key === "Enter" || e.key === "Tab") {
      e.preventDefault();
      e.stopImmediatePropagation();
      pick(active);
    } else if (e.key === "Escape") {
      e.preventDefault();
      close();
    }
  }, true);
  input.addEventListener("input", update);
  input.addEventListener("click", update);
  input.addEventListener("keyup", (e) => { if (e.key === "ArrowLeft" || e.key === "ArrowRight") update(); });
  input.addEventListener("blur", () => setTimeout(close, 150));
  return { close };
}

// attachMentions: @ in the textarea opens a list with the project's files.
// - input: the textarea; anchor: the element above which the list sits (positioned relatively)
// - search(query) -> Promise<[{ path, name, folder, changed? }]> (changed: changed on the task, with its label)
// Picking writes "@path " in place of the mention. Returns { close() }.
export function attachMentions(input, anchor, search) {
  return attachPicker(input, anchor, {
    find: mentionAt,
    search,
    insert: (f) => "@" + f.path + " ",
    row: (f) => {
      // the folder without a final "/": with direction rtl (cut on the left) the slash would jump to the front
      const dir = f.path.slice(0, Math.max(0, f.path.length - f.name.length)).replace(/[\\/]+$/, "");
      return [el("span", { class: "mention-name" }, f.name),
        f.changed ? el("span", { class: "mention-changed", title: "Changed on this task" }, "changed") : null,
        el("span", { class: "mention-dir" }, dir || f.folder)];
    },
    empty: (q) => (q ? "No matching file" : "Type to search files"),
    label: "Project files",
    idPrefix: "mention",
  });
}

// filterSkills: no capitals; first the ones that start with the text, then the ones that contain it.
export function filterSkills(skills, query) {
  const q = query.toLowerCase();
  if (!q) return skills;
  const starts = [], has = [];
  for (const s of skills) {
    const n = s.name.toLowerCase();
    if (n.startsWith(q)) starts.push(s);
    else if (n.includes(q)) has.push(s);
  }
  return starts.concat(has);
}

// attachSkills: "/" at the start of the message opens the project's skills.
// load() -> Promise<[{ name, description }]>; picking writes "/name ". Returns { close() }.
export function attachSkills(input, anchor, load) {
  return attachPicker(input, anchor, {
    find: slashAt,
    search: async (q) => filterSkills(await load(), q),
    insert: (s) => "/" + s.name + " ",
    row: (s) => [el("span", { class: "mention-name" }, s.name),
      el("span", { class: "mention-dir" }, s.description || "")],
    empty: (q) => (q ? "No matching skill" : "No skills in this project"),
    label: "Project skills",
    idPrefix: "skill",
  });
}
