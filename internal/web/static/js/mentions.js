import { el } from "./ui.js";

// Cuvantul de dinaintea cursorului, daca e o mentiune inceputa: "@" la inceput sau dupa spatiu,
// apoi orice fara spatiu. Intoarce { start, query } sau null.
export function mentionAt(text, caret) {
  const before = text.slice(0, caret);
  const m = /(^|\s)@([^\s@]*)$/.exec(before);
  if (!m) return null;
  return { start: caret - m[2].length - 1, query: m[2] };
}

// Skill-ul inceput la inceputul mesajului: "/" primul caracter si cursorul inca in primul cuvant.
// Intoarce { start: 0, query } sau null (un "/" in mijlocul textului, ex. o cale, nu conteaza).
export function slashAt(text, caret) {
  const m = /^\/(\S*)$/.exec(text.slice(0, caret));
  return m ? { start: 0, query: m[1] } : null;
}

// attachPicker: lista de sugestii deasupra unui textarea, comuna pentru "@" (fisiere) si "/" (skill-uri).
// - find(text, caret) -> { start, query } | null: tokenul de sub cursor
// - search(query) -> Promise<item[]>; insert(item) -> textul pus in locul tokenului
// - row(item) -> nodurile randului; empty(query) -> textul cand nu e nimic
// - label: aria-label-ul listei; idPrefix: id-urile randurilor (doua liste in acelasi composer)
// Sageti / Enter / Tab aleg, Esc inchide. Intoarce { close() }.
function attachPicker(input, anchor, { find, search, insert, row, empty, label, idPrefix }) {
  const list = el("ul", { class: "mention-list", role: "listbox", hidden: true, "aria-label": label });
  anchor.append(list);
  let items = [];   // rezultatele aratate
  let active = 0;   // randul selectat
  let token = null; // tokenul curent { start, query }
  let seq = 0;      // ultima cerere: un raspuns vechi nu suprascrie unul nou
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
      // mousedown, nu click: textarea-ul nu pierde focusul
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
    input.dispatchEvent(new Event("input", { bubbles: true })); // inaltimea textarea-ului, ciorna
    input.focus();
  }

  // capture: ruleaza inaintea Enter-ului care trimite mesajul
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

// attachMentions: @ in textarea deschide o lista cu fisierele proiectului.
// - input: textarea-ul; anchor: elementul deasupra caruia sta lista (pozitionat relativ)
// - search(query) -> Promise<[{ path, name, folder, changed? }]> (changed: modificat pe task, cu eticheta lui)
// Alegerea scrie "@cale " in locul mentiunii. Intoarce { close() }.
export function attachMentions(input, anchor, search) {
  return attachPicker(input, anchor, {
    find: mentionAt,
    search,
    insert: (f) => "@" + f.path + " ",
    row: (f) => {
      // folderul fara "/" final: cu direction rtl (taiere la stanga) slash-ul ar sari in fata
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

// filterSkills: fara litere mari; intai cele care incep cu textul, apoi cele care il contin.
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

// attachSkills: "/" la inceputul mesajului deschide skill-urile proiectului.
// load() -> Promise<[{ name, description }]>; alegerea scrie "/nume ". Intoarce { close() }.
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
