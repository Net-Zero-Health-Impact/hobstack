import { api } from "./api.js";
import { el } from "./ui.js";
import { languageFor } from "./highlight.js";
import { codeWithMarkers, copyText } from "./file-view.js";
import { renderDoc, scrollToAnchor } from "./md-doc.js";

export const isMac = /Mac|iPhone|iPad/.test(navigator.platform);
export const shortcutLabel = isMac ? "⌘P" : "Ctrl+P";
// modKey: Cmd on macOS, Ctrl elsewhere (on macOS Ctrl+P / Ctrl+C stay with the text fields)
export const modKey = (e) => (isMac ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey);

// searchFiles: search by name, in the order of codefiles.SearchIdx: name starts with q, name
// contains q, path contains q; on a tie the shorter name, then the path. items: [{ folder, path }].
export function searchFiles(items, q, limit) {
  q = q.trim().toLowerCase();
  if (!q) return [];
  const hits = [];
  for (const it of items) {
    const lp = it.path.toLowerCase();
    const name = lp.slice(lp.lastIndexOf("/") + 1);
    const tier = name.startsWith(q) ? 0 : name.includes(q) ? 1 : lp.includes(q) ? 2 : -1;
    if (tier >= 0) hits.push({ it, tier, n: name.length, lp });
  }
  hits.sort((a, b) => a.tier - b.tier || a.n - b.n || (a.lp < b.lp ? -1 : a.lp > b.lp ? 1 : 0));
  return hits.slice(0, limit).map((h) => h.it);
}

// absPath: the absolute path, with the project folder's separator
function absPath(folder, rel) {
  const sep = folder.path.includes("\\") && !folder.path.includes("/") ? "\\" : "/";
  return folder.path.replace(/[\\/]+$/, "") + sep + rel.split("/").join(sep);
}

// openCodeExplorer: the project's code explorer, read-only (Cmd/Ctrl+P).
// - defaultAgentId: the agent for "Ask" (the one in the panel or the root)
// - onAsk(agentId, text): opens the agent's chat with the text at the start of the field
// - onClose(): after closing
// Returns { close() }.
// previewKind: how the file can be viewed besides code ("image" | "svg" | "html" | "markdown" | null)
const IMAGE_EXT = new Set(["png", "jpg", "jpeg", "gif", "webp", "avif", "bmp", "ico"]);
export function previewKind(path) {
  const ext = (path.split(".").pop() || "").toLowerCase();
  if (IMAGE_EXT.has(ext)) return "image";
  if (ext === "svg") return "svg";
  if (ext === "html" || ext === "htm") return "html";
  if (ext === "md" || ext === "markdown" || ext === "mdown" || ext === "mkd") return "markdown";
  return null;
}

// start: { folder, path, line, to } opens that file directly, with the lines selected (paths from chat)
export function openCodeExplorer({ projectId, project, defaultAgentId, onAsk, onClose, start }) {
  const storeKey = `hobstack-code-${projectId}`;
  let saved = {};
  try { saved = JSON.parse(localStorage.getItem(storeKey) || "{}") || {}; } catch {}
  const openDirs = new Set(Array.isArray(saved.open) ? saved.open : []); // "<folderId>/<path>" ("<id>/" = root)
  let folders = [];        // the /tree response
  let all = [];            // [{ folder, path }] for search
  let fileSet = new Set(); // "<folderId>/<path>" of all, for the links of a Markdown preview
  let mdView = saved.md === "preview" ? "preview" : "code"; // how .md files open (the last choice, kept)
  let pendingAnchor = null; // the heading to scroll to once the next Markdown preview is drawn
  let current = null;      // { folder, path } open
  let sel = null;          // { from, to } the selected lines
  let anchorLine = null;   // the line Shift+click starts from
  let agentId = defaultAgentId;
  let seq = 0;             // the last file request
  let results = [];        // the search results
  let active = 0;          // the chosen result
  let closed = false;

  const agents = (project.agents || []).filter((a) => !a.detached);
  const agentName = (id) => agents.find((a) => a.id === id)?.name || "agent";

  function persist() {
    try { localStorage.setItem(storeKey, JSON.stringify({ open: [...openDirs], last: current, md: mdView })); } catch {}
  }

  // ---------- paths for copying and chat ----------
  const folderOf = (id) => folders.find((f) => f.id === id);
  // copyPath: relative in the folder; with several folders, prefixed with the folder name
  const copyPath = (c) => (folders.length > 1 ? `${folderOf(c.folder).name}/${c.path}` : c.path);
  // chatPath: like @ in chat: relative to the agent's folder, otherwise absolute
  function chatPath(c, aid) {
    const a = agents.find((x) => x.id === aid);
    const home = a?.folderId ?? folders[0]?.id;
    return c.folder === home ? c.path : absPath(folderOf(c.folder), c.path);
  }
  const lines = () => (sel ? (sel.from === sel.to ? `:${sel.from}` : `:${sel.from}-${sel.to}`) : "");

  // ---------- DOM ----------
  const search = el("input", { type: "search", class: "cx-search", placeholder: "Go to file…", "aria-label": "Go to file",
    autocomplete: "off", spellcheck: "false" });
  const resultsBox = el("ul", { class: "cx-results", role: "listbox", hidden: true });
  const tree = el("nav", { class: "cx-tree", "aria-label": "Project files" }, el("p", { class: "hint" }, "Loading..."));
  const pathBox = el("span", { class: "change-path" });
  const menuBox = el("div", { class: "cx-menu", hidden: true });
  const moreBtn = el("button", { type: "button", class: "btn small", "aria-label": "More", hidden: true,
    onclick: (e) => { e.stopPropagation(); toggleMenu([["Copy absolute path", () => copyText(absPath(folderOf(current.folder), current.path))]]); } }, "⋯");
  const copyBtn = el("button", { type: "button", class: "btn small", hidden: true, onclick: () => copyText(copyPath(current)) }, "Copy path");
  // search in the open file (Cmd/Ctrl+F): the field, "3 of 17", arrows, Aa, close
  const findInput = el("input", { type: "text", class: "cx-find-input", placeholder: "Find in file", "aria-label": "Find in file",
    autocomplete: "off", spellcheck: "false" });
  const findCount = el("span", { class: "cx-find-count", "aria-live": "polite" });
  const findCase = el("button", { type: "button", class: "btn small cx-find-case", title: "Match case", "aria-pressed": "false",
    onclick: () => { findCase.setAttribute("aria-pressed", String(findCase.getAttribute("aria-pressed") !== "true")); runFind(); findInput.focus(); } }, "Aa");
  const findBar = el("div", { class: "cx-find", hidden: true, role: "search" }, findInput, findCount,
    el("button", { type: "button", class: "btn small", title: "Previous (Shift+Enter)", "aria-label": "Previous match", onclick: () => stepFind(-1) }, "↑"),
    el("button", { type: "button", class: "btn small", title: "Next (Enter)", "aria-label": "Next match", onclick: () => stepFind(1) }, "↓"),
    findCase,
    el("button", { type: "button", class: "btn small", "aria-label": "Close search", onclick: () => closeFind() }, "×"));
  const findBtn = el("button", { type: "button", class: "btn small", hidden: true, title: "Find in file (" + (isMac ? "⌘F" : "Ctrl+F") + ")",
    "aria-label": "Find in file", onclick: () => openFind() }, "Find");
  // Preview / Code: images and SVGs show directly, HTML pages only on the button
  let mode = "code";      // "code" | "preview" for the open file
  const viewBtn = el("button", { type: "button", class: "btn small", hidden: true, onclick: () => toggleView() }, "Preview");
  const codeBox = el("div", { class: "cx-code" }, el("p", { class: "hint cx-empty" }, `Pick a file on the left or search with ${shortcutLabel}.`));
  const bar = el("div", { class: "cx-bar", hidden: true });
  const closeBtn = el("button", { type: "button", class: "modal-close", "aria-label": "Close", onclick: () => close() }, "×");
  const box = el("div", { class: "modal cx", role: "dialog", "aria-modal": "true", "aria-label": "Code explorer" },
    el("div", { class: "cx-top" }, el("div", { class: "cx-search-wrap" }, search, resultsBox), closeBtn),
    el("div", { class: "cx-main" }, tree,
      el("div", { class: "cx-view" },
        el("div", { class: "fv-head cx-head" }, pathBox, findBar, el("span", { class: "fv-actions" }, viewBtn, findBtn, copyBtn, moreBtn), menuBox),
        codeBox, bar)));
  const overlay = el("div", { class: "modal-overlay cx-overlay", onclick: (e) => { if (e.target === overlay) close(); } }, box);
  const before = document.activeElement;

  // ---------- the small menu (⋯ and agent choice) ----------
  function toggleMenu(items, anchor) {
    if (!menuBox.hidden) { menuBox.hidden = true; return; }
    menuBox.replaceChildren(...items.map(([label, fn]) => el("button", { type: "button", class: "filter-item",
      onclick: () => { menuBox.hidden = true; fn(); } }, label)));
    menuBox.classList.toggle("cx-menu-bar", !!anchor);
    if (anchor) { bar.append(menuBox); } else { box.querySelector(".cx-head").append(menuBox); }
    menuBox.hidden = false;
  }

  // ---------- the tree ----------
  // buildNode: { dirs: Map(name -> node), files: [name] } from the list of paths
  function buildNode(files) {
    const root = { dirs: new Map(), files: [] };
    for (const p of files) {
      const parts = p.split("/");
      let n = root;
      for (const d of parts.slice(0, -1)) {
        if (!n.dirs.has(d)) n.dirs.set(d, { dirs: new Map(), files: [] });
        n = n.dirs.get(d);
      }
      n.files.push(parts[parts.length - 1]);
    }
    return root;
  }

  // toggleDir: expands / collapses a folder and keeps focus on its button (by key)
  function toggleDir(key) {
    if (openDirs.has(key)) openDirs.delete(key); else openDirs.add(key);
    persist();
    renderTree();
    tree.querySelector(`.cx-dir[data-key="${CSS.escape(key)}"]`)?.focus();
  }
  const fileKey = (c) => `${c.folder}:${c.path}`;

  // renderDir: the rows of an expanded folder; subfolders are drawn only if open.
  // Sorted names are kept on the node (sorting is done once, not on every draw).
  function renderDir(f, node, dir, depth, out) {
    const pad = `${10 + depth * 14}px`;
    node.dirNames ||= [...node.dirs.keys()].sort((a, b) => a.localeCompare(b));
    node.fileNames ||= [...node.files].sort((a, b) => a.localeCompare(b));
    for (const name of node.dirNames) {
      const path = dir + name + "/";
      const key = `${f.id}/${path}`;
      const open = openDirs.has(key);
      out.push(el("button", { type: "button", class: "cx-dir", style: `padding-left:${pad}`, "aria-expanded": String(open),
        "data-key": key, onclick: () => toggleDir(key) },
        el("span", { class: "cx-caret" }, open ? "▾" : "▸"), name));
      if (open) renderDir(f, node.dirs.get(name), path, depth + 1, out);
    }
    for (const name of node.fileNames) {
      const path = dir + name;
      const on = current && current.folder === f.id && current.path === path;
      out.push(el("button", { type: "button", class: "cx-file" + (on ? " on" : ""), style: `padding-left:${pad}`, title: path,
        "data-key": fileKey({ folder: f.id, path }), "aria-current": on ? "true" : null,
        onclick: () => openFile({ folder: f.id, path }, false) }, name));
    }
  }

  // markCurrent: only the highlight of the open file (no redraw: focus in the tree stays)
  function markCurrent() {
    const k = current ? fileKey(current) : "";
    for (const b of tree.querySelectorAll(".cx-file")) {
      const on = b.dataset.key === k;
      b.classList.toggle("on", on);
      if (on) b.setAttribute("aria-current", "true"); else b.removeAttribute("aria-current");
    }
  }

  function renderTree() {
    const out = [];
    for (const f of folders) {
      const key = `${f.id}/`;
      const open = openDirs.has(key);
      out.push(el("button", { type: "button", class: "cx-dir cx-root", "aria-expanded": String(open),
        "data-key": key, onclick: () => toggleDir(key) },
        el("span", { class: "cx-caret" }, open ? "▾" : "▸"), f.name));
      if (!open) continue;
      if (f.error) { out.push(el("p", { class: "hint cx-note" }, f.error)); continue; }
      f.node ||= buildNode(f.files);
      renderDir(f, f.node, "", 1, out);
      if (f.truncated) out.push(el("p", { class: "hint cx-note" }, `Only the first ${f.files.length} files are listed; use search.`));
    }
    tree.replaceChildren(...out);
  }

  // reveal: expands the file's parent folders (redraws only if something was opened) and brings it into the visible area
  function reveal(c) {
    const parts = c.path.split("/");
    const need = [`${c.folder}/`];
    for (let i = 1; i < parts.length; i++) need.push(`${c.folder}/${parts.slice(0, i).join("/")}/`);
    const missing = need.filter((k) => !openDirs.has(k));
    if (missing.length) {
      for (const k of missing) openDirs.add(k);
      persist();
      renderTree();
    } else {
      markCurrent();
    }
    tree.querySelector(".cx-file.on")?.scrollIntoView({ block: "nearest" });
  }

  async function loadTree() {
    try {
      const res = await api(`/api/projects/${projectId}/tree`);
      if (closed) return;
      folders = res.folders || [];
      all = folders.flatMap((f) => f.files.map((path) => ({ folder: f.id, path })));
      fileSet = new Set(all.map((x) => `${x.folder}/${x.path}`));
      search.disabled = false;
      // what was typed while the list loaded is searched now
      if (search.value.trim()) { results = searchFiles(all, search.value, 50); active = 0; if (document.activeElement === search) renderResults(); }
      // on first open: the first folder's root expanded
      if (!openDirs.size && folders[0]) openDirs.add(`${folders[0].id}/`);
      renderTree();
    } catch (err) {
      if (closed) return;
      search.disabled = true;
      tree.replaceChildren(el("p", { class: "hint cx-note" }, err.message),
        el("button", { type: "button", class: "btn small", onclick: () => { tree.replaceChildren(el("p", { class: "hint" }, "Loading...")); loadTree(); } }, "Retry"));
    }
  }

  // ---------- the file ----------
  async function openFile(c, doReveal = true) {
    current = { folder: c.folder, path: c.path };
    sel = null;
    anchorLine = null;
    bar.hidden = true;
    persist();
    if (doReveal) reveal(current); else markCurrent();
    const f = folderOf(c.folder);
    const cut = c.path.lastIndexOf("/") + 1;
    pathBox.replaceChildren(el("span", { class: "change-dir" }, (folders.length > 1 ? f.name + "/" : "") + c.path.slice(0, cut)),
      el("span", { class: "change-name" }, c.path.slice(cut)));
    copyBtn.hidden = moreBtn.hidden = false;
    setHasCode(false);
    const kind = previewKind(c.path);
    mode = kind === "image" || kind === "svg" ? "preview" : kind === "markdown" ? mdView : "code";
    viewBtn.hidden = kind !== "svg" && kind !== "html" && kind !== "markdown";
    await showView(c);
  }

  // showView: the current file as preview (image / page) or as code
  async function showView(c) {
    viewBtn.textContent = mode === "preview" ? "Code" : "Preview";
    if (mode === "preview") {
      ++seq; // an older code response no longer overwrites the preview
      setHasCode(false);
      bar.hidden = true;
      if (!findBar.hidden) closeFind();
      if (previewKind(c.path) === "markdown") { await markdownView(c); return; }
      codeBox.replaceChildren(previewNode(c));
      return;
    }
    const v = await fetchText(c);
    if (!v) return;
    codeBox.replaceChildren(codeWithMarkers(v.content, languageFor(c.path), null));
    setHasCode(true);
    codeBox.scrollTop = 0;
    codeBox.scrollLeft = 0;
    if (!findBar.hidden) runFind();
  }

  // markdownView: the .md file rendered as a document; its links to other files of the folder open them here
  async function markdownView(c) {
    const v = await fetchText(c);
    if (!v) return;
    const has = (p) => fileSet.has(`${c.folder}/${p}`);
    const doc = renderDoc(v.content, {
      filePath: c.path,
      hasFile: has,
      imageUrl: (p) => (has(p) ? rawUrl({ folder: c.folder, path: p }) : null),
      openFile: (p, anchor) => { pendingAnchor = anchor || null; openFile({ folder: c.folder, path: p }); },
    });
    codeBox.replaceChildren(el("div", { class: "cx-preview cx-preview-md" }, doc));
    const box = codeBox.firstElementChild;
    box.scrollTop = 0;
    if (pendingAnchor) scrollToAnchor(doc, pendingAnchor);
    pendingAnchor = null;
  }

  // fetchText: the file's text from the server, or null after showing why there is none (or a newer request won)
  async function fetchText(c) {
    codeBox.replaceChildren(el("p", { class: "hint cx-empty" }, "Loading..."));
    const my = ++seq;
    try {
      const q = new URLSearchParams({ folder: String(c.folder), path: c.path });
      const v = await api(`/api/projects/${projectId}/code-file?${q}`);
      if (my !== seq || closed) return null;
      const why = v.notRegular ? "Not a regular file (a folder or a git submodule): no preview."
        : v.binary ? "Binary file: no preview." : v.tooLarge ? "The file is larger than 1 MB: no preview." : "";
      if (why) { codeBox.replaceChildren(el("p", { class: "hint cx-empty" }, why)); return null; }
      return v;
    } catch (err) {
      if (my !== seq || closed) return null;
      if (err.status === 404) {
        codeBox.replaceChildren(el("p", { class: "hint cx-empty" }, "The file no longer exists."));
        loadTree(); // the list may be up to 30 s old
      } else {
        codeBox.replaceChildren(el("p", { class: "hint cx-empty" }, err.message));
      }
      return null;
    }
  }

  function toggleView() {
    if (!current || viewBtn.hidden) return;
    mode = mode === "preview" ? "code" : "preview";
    if (previewKind(current.path) === "markdown") { mdView = mode; persist(); }
    showView(current);
  }

  // rawUrl: the file as is; the path in the URL, so an HTML page loads its CSS and relative images
  function rawUrl(c) {
    return `/api/projects/${projectId}/raw/${c.folder}/${c.path.split("/").map(encodeURIComponent).join("/")}`;
  }

  function previewNode(c) {
    const name = c.path.slice(c.path.lastIndexOf("/") + 1);
    if (previewKind(c.path) === "html") {
      // opaque origin (sandbox without allow-same-origin, and in the response's CSP): the page does not touch HobStack
      return el("div", { class: "cx-preview cx-preview-page" },
        el("iframe", { src: rawUrl(c), title: name, sandbox: "allow-scripts allow-forms allow-popups allow-modals" }));
    }
    const img = el("img", { src: `${rawUrl(c)}?v=${Date.now()}`, alt: name });
    const info = el("span", { class: "hint cx-preview-info" });
    img.addEventListener("load", () => { info.textContent = `${img.naturalWidth} × ${img.naturalHeight}`; });
    img.addEventListener("error", () => { info.textContent = "This image can't be shown."; });
    return el("div", { class: "cx-preview cx-preview-img" }, img, info);
  }

  // ---------- line selection ----------
  function paintSelection() {
    const rows = codeBox.querySelectorAll(".fv-line");
    rows.forEach((row, i) => row.classList.toggle("cx-sel", !!sel && i + 1 >= sel.from && i + 1 <= sel.to));
    if (!sel) { bar.hidden = true; return; }
    const askBtn = el("button", { type: "button", class: "btn small primary", onclick: () => ask(agentId) }, `Ask ${agentName(agentId)}`);
    const pick = agents.length > 1 ? el("button", { type: "button", class: "btn small primary cx-pick", "aria-label": "Ask another agent",
      onclick: (e) => { e.stopPropagation(); toggleMenu(agents.filter((a) => a.id !== agentId).map((a) => [`Ask ${a.name}`, () => { agentId = a.id; ask(a.id); }]), true); } }, "▾") : null;
    bar.replaceChildren(el("button", { type: "button", class: "btn small", onclick: () => copyText(copyPath(current) + lines()) }, "Copy reference"),
      el("span", { class: "cx-ask" }, askBtn, pick));
    bar.hidden = false;
  }

  codeBox.addEventListener("click", (e) => {
    const num = e.target.closest(".fv-num");
    if (!num || !current) return;
    const n = Number(num.textContent);
    if (!n) return;
    if (e.shiftKey && anchorLine) sel = { from: Math.min(anchorLine, n), to: Math.max(anchorLine, n) };
    else if (sel && sel.from === n && sel.to === n) { sel = null; anchorLine = null; }
    else { sel = { from: n, to: n }; anchorLine = n; }
    window.getSelection()?.removeAllRanges(); // Shift+click does not leave text selected
    paintSelection();
  });

  function ask(aid) {
    const text = `@${chatPath(current, aid)}${lines()} `;
    close();
    onAsk(aid, text);
  }

  // ---------- search ----------
  function renderResults() {
    if (!results.length) {
      resultsBox.hidden = !search.value.trim();
      resultsBox.replaceChildren(el("li", { class: "mention-empty" }, "No matching file"));
      return;
    }
    resultsBox.replaceChildren(...results.map((r, i) => {
      const cut = r.path.lastIndexOf("/") + 1;
      const f = folderOf(r.folder);
      return el("li", { class: "mention-item" + (i === active ? " active" : ""), role: "option", "aria-selected": String(i === active),
        onmousedown: (e) => { e.preventDefault(); choose(i); } },
        el("span", { class: "mention-name" }, r.path.slice(cut)),
        el("span", { class: "mention-dir" }, (folders.length > 1 ? f.name + "/" : "") + r.path.slice(0, cut)));
    }));
    resultsBox.hidden = false;
    resultsBox.children[active]?.scrollIntoView({ block: "nearest" });
  }
  function choose(i) {
    const r = results[i];
    if (!r) return;
    search.value = "";
    results = [];
    resultsBox.hidden = true;
    openFile(r);
  }
  search.addEventListener("input", () => { results = searchFiles(all, search.value, 50); active = 0; renderResults(); });
  search.addEventListener("keydown", (e) => {
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      if (!results.length) return;
      e.preventDefault();
      active = (active + (e.key === "ArrowDown" ? 1 : results.length - 1)) % results.length;
      renderResults();
    } else if (e.key === "Enter") {
      e.preventDefault();
      choose(active);
    }
  });
  search.addEventListener("blur", () => setTimeout(() => { resultsBox.hidden = true; }, 150));
  search.addEventListener("focus", () => { if (search.value.trim()) renderResults(); });

  // in the tree: right arrow expands a folder, left collapses it (Enter works like a click on the button)
  tree.addEventListener("keydown", (e) => {
    const b = e.target.closest(".cx-dir");
    if (!b) return;
    const open = b.getAttribute("aria-expanded") === "true";
    if ((e.key === "ArrowRight" && !open) || (e.key === "ArrowLeft" && open)) {
      e.preventDefault();
      toggleDir(b.dataset.key); // redraws and puts focus back on the same folder
    }
  });

  // ---------- search in file ----------
  // Results are marked with <mark> in the already colored text nodes (a match can span several
  // color <span>s: then it has several <mark>s, with the same data-i).
  const MAX_HITS = 2000;
  let hasCode = false;
  let hits = [];          // [{ line, marks: [mark] }]
  let hitIdx = -1;
  let findTimer = null;

  function setHasCode(on) {
    hasCode = on;
    findBtn.hidden = !on || !findBar.hidden;
    if (!on) { hits = []; hitIdx = -1; findCount.textContent = ""; }
  }

  function openFind() {
    if (!hasCode) return;
    findBar.hidden = false;
    findBtn.hidden = true;
    findInput.focus();
    findInput.select();
    if (findInput.value) runFind();
  }

  function closeFind() {
    clearMarks();
    hits = [];
    hitIdx = -1;
    findCount.textContent = "";
    findBar.hidden = true;
    findBtn.hidden = !hasCode;
  }

  // clearMarks: removes the <mark>s and glues the text nodes back
  function clearMarks() {
    const rows = new Set();
    for (const m of codeBox.querySelectorAll("mark.cx-hit")) {
      rows.add(m.parentNode);
      m.replaceWith(...m.childNodes);
    }
    for (const r of rows) r.normalize();
  }

  // wrapRange: marks the characters [start, end) of a row's text; returns the <mark>s created
  function wrapRange(rowEl, start, end, i) {
    const marks = [];
    const walker = document.createTreeWalker(rowEl, NodeFilter.SHOW_TEXT);
    const nodes = [];
    let pos = 0;
    for (let n = walker.nextNode(); n; n = walker.nextNode()) { nodes.push([n, pos]); pos += n.length; }
    for (const [node, at] of nodes) {
      const len = node.length; // splitText shortens the node: the length from before
      const s = Math.max(start, at), e = Math.min(end, at + len);
      if (s >= e) continue;
      let target = node;
      if (s > at) target = target.splitText(s - at);
      if (e < at + len) target.splitText(e - s);
      const m = el("mark", { class: "cx-hit", "data-i": String(i) });
      target.replaceWith(m);
      m.append(target);
      marks.push(m);
    }
    return marks;
  }

  function runFind() {
    clearTimeout(findTimer);
    clearMarks();
    hits = [];
    hitIdx = -1;
    const q = findInput.value;
    if (!q || !hasCode) { findCount.textContent = ""; return; }
    const matchCase = findCase.getAttribute("aria-pressed") === "true";
    const needle = matchCase ? q : q.toLowerCase();
    const rows = codeBox.querySelectorAll(".fv-line .fv-text");
    let capped = false;
    for (let li = 0; li < rows.length && !capped; li++) {
      const text = matchCase ? rows[li].textContent : rows[li].textContent.toLowerCase();
      const found = [];
      for (let at = text.indexOf(needle); at >= 0; at = text.indexOf(needle, at + needle.length)) {
        if (hits.length + found.length >= MAX_HITS) { capped = true; break; }
        found.push(at);
      }
      // right to left: splitting nodes does not move the positions of the remaining matches
      const base = hits.length;
      const lineHits = found.map((at, k) => ({ line: li + 1, marks: [], at, k }));
      for (let k = found.length - 1; k >= 0; k--) lineHits[k].marks = wrapRange(rows[li], found[k], found[k] + needle.length, base + k);
      for (const h of lineHits) hits.push({ line: h.line, marks: h.marks });
    }
    findCount.dataset.capped = capped ? "1" : "";
    if (!hits.length) { findCount.textContent = "No results"; return; }
    // first result from the selected line (or from the start)
    const from = sel ? hits.findIndex((h) => h.line >= sel.from) : 0;
    showHit(from < 0 ? 0 : from);
  }

  function showHit(i) {
    for (const m of hits[hitIdx]?.marks || []) m.classList.remove("cx-hit-cur");
    hitIdx = i;
    const h = hits[i];
    for (const m of h.marks) m.classList.add("cx-hit-cur");
    findCount.textContent = `${i + 1} of ${hits.length}${findCount.dataset.capped ? "+" : ""}`;
    h.marks[0]?.scrollIntoView({ block: "center", inline: "nearest" });
  }

  function stepFind(d) {
    if (!hits.length) return;
    showHit((hitIdx + d + hits.length) % hits.length);
    findInput.focus();
  }

  findInput.addEventListener("input", () => { clearTimeout(findTimer); findTimer = setTimeout(runFind, 120); });
  findInput.addEventListener("keydown", (e) => {
    if (e.key !== "Enter") return;
    e.preventDefault();
    if (findTimer) { clearTimeout(findTimer); findTimer = null; if (!hits.length && findInput.value) runFind(); }
    if (modKey(e)) {
      // Cmd/Ctrl+Enter: the result's line becomes the selection (Copy reference / Ask)
      const h = hits[hitIdx];
      if (!h) return;
      sel = { from: h.line, to: h.line };
      anchorLine = h.line;
      paintSelection();
      return;
    }
    stepFind(e.shiftKey ? -1 : 1);
  });

  // ---------- keyboard ----------
  // on window, in capture: runs before the listeners on document (file modal, task modal);
  // keys handled here are stopped with stopImmediatePropagation
  function onKey(e) {
    if (e.target?.closest?.(".omni")) return; // keys from the shared field (Cmd/Ctrl+K)
    const mod = modKey(e);
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopImmediatePropagation();
      if (!menuBox.hidden) menuBox.hidden = true;
      else if (!findBar.hidden && (document.activeElement === findInput || !sel)) closeFind();
      else if (document.activeElement === search && search.value) { search.value = ""; results = []; resultsBox.hidden = true; }
      else if (sel) { sel = null; anchorLine = null; paintSelection(); }
      else close();
    } else if (mod && !e.shiftKey && e.key.toLowerCase() === "f") {
      e.preventDefault();
      e.stopImmediatePropagation();
      if (hasCode) openFind();
    } else if (e.key === "Tab") {
      e.stopImmediatePropagation();
    } else if (mod && e.shiftKey && e.key.toLowerCase() === "c" && current) {
      e.preventDefault();
      e.stopImmediatePropagation();
      copyText(copyPath(current));
    } else if (mod && !e.shiftKey && e.key.toLowerCase() === "c" && current
      && !(document.activeElement?.tagName === "INPUT" && document.activeElement.selectionStart !== document.activeElement.selectionEnd)
      && !(window.getSelection()?.toString())) {
      e.preventDefault();
      e.stopImmediatePropagation();
      copyText(copyPath(current) + lines());
    }
  }
  const onDocClick = (e) => { if (!menuBox.hidden && !menuBox.contains(e.target)) menuBox.hidden = true; };

  function close() {
    if (closed) return;
    closed = true;
    overlay.remove();
    window.removeEventListener("keydown", onKey, true);
    document.removeEventListener("click", onDocClick);
    before?.focus?.();
    onClose?.();
  }

  window.addEventListener("keydown", onKey, true);
  document.addEventListener("click", onDocClick);
  document.body.append(overlay);
  search.focus(); // active from the start: keys do not reach the field below while the list loads
  // goTo: the file from chat, with the line selected and brought to the middle
  async function goTo(ref) {
    await openFile({ folder: ref.folder, path: ref.path });
    if (closed || !ref.line || current?.path !== ref.path || current?.folder !== ref.folder) return;
    const rows = codeBox.querySelectorAll(".fv-line");
    const row = rows[ref.line - 1];
    if (!row) return;
    sel = { from: ref.line, to: Math.min(Math.max(ref.to || ref.line, ref.line), rows.length) };
    anchorLine = ref.line;
    paintSelection();
    row.scrollIntoView({ block: "center" });
  }

  loadTree().then(() => {
    if (closed) return;
    const inList = (c) => c && all.some((x) => x.folder === c.folder && x.path === c.path);
    // the file requested from chat, otherwise the last open file, if it is still in the list
    if (inList(start)) goTo(start);
    else if (inList(saved.last)) openFile(saved.last);
    search.focus();
  });
  return { close, goTo };
}
