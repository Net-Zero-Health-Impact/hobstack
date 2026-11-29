import { el } from "./ui.js";
import { highlightInto, languageFor } from "./highlight.js";

// Minimal Markdown for the texts written by agents (reports, messages).
// It knows: paragraphs, lists (- * 1.), headings (#), ``` blocks and diff lines (+/-),
// and inline: `code` and **bold**. Everything is built with el(), so the text
// stays text: an agent cannot inject HTML.
//
// stats (optional): Map path -> { added, removed, kind } from the Changes tab;
// a `code` that names a modified file gets +N −M next to it.

// fileStat: looks up the file named in a `code` (e.g. "lang/ro/catalog.php" or
// "views/x.blade.php:19"); the paths in Changes are relative to the agent's folder
// (or absolute), so we also accept a suffix match.
function fileStat(code, stats) {
  if (!stats || !stats.size) return null;
  const name = code.trim().replace(/:\d+(-\d+)?$/, "").replace(/^\.\//, "");
  if (!name || /\s/.test(name)) return null;
  if (stats.has(name)) return stats.get(name);
  for (const [path, s] of stats) {
    if (path.endsWith("/" + name) || name.endsWith("/" + path)) return s;
  }
  return null;
}

// statBadge: "+3 −1" (and "new" for created files)
export function statBadge(s) {
  return el("span", { class: "md-stat" },
    s.kind === "create" ? el("span", { class: "change-new" }, "new") : null,
    el("span", { class: s.added ? "change-add" : "change-add zero" }, `+${s.added}`),
    el("span", { class: s.removed ? "change-del" : "change-del zero" }, `−${s.removed}`));
}

// plain: plain text; modified-file paths written without `` also get +N −M
function plain(text, stats) {
  if (!stats || !stats.size) return [text];
  const out = [];
  const re = /[\w.\-/\\]+\.\w+(:\d+)?/g;
  let last = 0, m;
  while ((m = re.exec(text))) {
    const s = fileStat(m[0], stats);
    if (!s) continue;
    if (m.index > last) out.push(text.slice(last, m.index));
    out.push(el("span", { class: "md-file" }, el("span", { class: "md-path" }, m[0]), statBadge(s)));
    last = re.lastIndex;
  }
  if (last < text.length) out.push(text.slice(last));
  return out;
}

// inline: `code` and **bold**; the rest stays text
function inline(text, stats) {
  const out = [];
  const re = /`([^`]+)`|\*\*([^*]+)\*\*/g;
  let last = 0, m;
  while ((m = re.exec(text))) {
    if (m.index > last) out.push(...plain(text.slice(last, m.index), stats));
    if (m[1] != null) {
      const s = fileStat(m[1], stats);
      out.push(s ? fileLabel(m[1], s) : el("code", {}, m[1]));
    } else {
      out.push(el("strong", {}, ...inline(m[2], stats)));
    }
    last = re.lastIndex;
  }
  if (last < text.length) out.push(...plain(text.slice(last), stats));
  return out;
}

// paragraph: simple lines stay on separate rows (agents often write that way)
function para(lines, stats) {
  const kids = [];
  lines.forEach((l, i) => {
    if (i) kids.push(el("br"));
    kids.push(...inline(l, stats));
  });
  return el("p", {}, kids);
}

function diffLine(l) {
  const cls = l[0] === "+" ? "diff-add" : l[0] === "-" ? "diff-del" : "diff-ctx";
  return el("div", { class: `diff-line ${cls}` }, l);
}

const LIST = /^\s*([-*]|\d+[.)])\s+(.*)$/;
const DIFF = /^[+-](\s|$)/;

// renderMarkdown returns a <div class="md"> with the formatted text.
export function renderMarkdown(text, stats) {
  const root = el("div", { class: "md" });
  const lines = String(text || "").replace(/\r\n?/g, "\n").split("\n");
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    if (!line.trim()) { i++; continue; }

    // ``` ... ``` block
    if (/^\s*```/.test(line)) {
      const tag = (/^\s*```\s*([\w#+.-]*)/.exec(line)[1] || "").toLowerCase(); // ```php -> "php"
      const body = [];
      i++;
      while (i < lines.length && !/^\s*```/.test(lines[i])) body.push(lines[i++]);
      i++; // the closing ``` (or the end of the text)
      const diffy = body.some((l) => DIFF.test(l));
      if (!diffy) {
        // the code is colored by the label (```php, ```ts); without a label, guessed
        const code = el("code", {});
        highlightInto(code, body.join("\n"), tag ? (languageFor("x." + tag) || tag) : null);
        root.append(codeBlock(el("pre", { class: "md-pre" }, code), body.join("\n")));
        continue;
      }
      root.append(el("pre", { class: "md-pre diff" }, body.map(diffLine)));
      continue;
    }

    // diff lines pasted in the text: a run of "+ "/"- " lines in which at least one "+" appears
    // (otherwise it is an ordinary list with "-")
    if (DIFF.test(line)) {
      let j = i;
      while (j < lines.length && DIFF.test(lines[j])) j++;
      const body = lines.slice(i, j);
      if (body.some((l) => l[0] === "+")) {
        root.append(el("div", { class: "md-pre diff" }, body.map(diffLine)));
        i = j;
        continue;
      }
    }

    const h = /^(#{1,6})\s+(.*)$/.exec(line);
    if (h) {
      root.append(el("p", { class: "md-h" }, inline(h[2], stats)));
      i++;
      continue;
    }

    if (LIST.test(line)) {
      const ordered = /^\s*\d/.test(line);
      const start = ordered ? parseInt(line, 10) : null; // "2." stays 2, does not become 1
      const items = [];
      while (i < lines.length && lines[i].trim()) {
        const m = LIST.exec(lines[i]);
        if (m && (/^\d/.test(m[1]) === ordered)) items.push([m[2]]);
        else if (m) break; // another kind of list: a new block starts
        else if (items.length) items[items.length - 1].push(lines[i].trim()); // the continuation of the item
        i++;
      }
      root.append(el(ordered ? "ol" : "ul", { start: start > 1 ? start : null }, items.map((it) => el("li", {}, para(it, stats)))));
      continue;
    }

    const body = [];
    while (i < lines.length && lines[i].trim() && !LIST.test(lines[i]) && !/^\s*```/.test(lines[i])
      && !/^#{1,6}\s/.test(lines[i]) && !DIFF.test(lines[i])) body.push(lines[i++]);
    if (!body.length) body.push(lines[i++]); // line "+ x" without a pair: stays text
    root.append(para(body, stats));
  }
  return root;
}

// changeStats: Map path -> { added, removed, kind, path, open? } from the /changes response
// (the same file from several runs is summed up). onOpen(path), if given, makes the label clickable.
export function changeStats(data, onOpen) {
  const stats = new Map();
  for (const run of data?.runs || []) {
    for (const f of run.files || []) {
      const s = stats.get(f.path) || { added: 0, removed: 0, kind: f.kind, path: f.path, open: onOpen ? () => onOpen(f.path) : null };
      s.added += f.added;
      s.removed += f.removed;
      if (f.kind === "create") s.kind = "create";
      stats.set(f.path, s);
    }
  }
  return stats;
}

// fileLabel: `path` +N −M; with s.open, clickable (opens the file modal)
function fileLabel(code, s) {
  if (!s.open) return el("span", { class: "md-file" }, el("code", {}, code), statBadge(s));
  return el("span", { class: "md-file md-file-link", role: "button", tabindex: "0", title: "View file",
    onclick: () => s.open(), onkeydown: (e) => { if (e.key === "Enter") s.open(); } }, el("code", {}, code), statBadge(s));
}

// codeBlock: the code block with the Copy button (copies the raw text, not the colored one).
export function codeBlock(pre, raw) {
  const btn = el("button", { type: "button", class: "copy-code", "aria-label": "Copy code" }, "Copy");
  btn.addEventListener("click", async (e) => {
    e.stopPropagation();
    try {
      await navigator.clipboard.writeText(raw);
    } catch {
      // without the Clipboard API (insecure context): selection + execCommand
      const ta = el("textarea", { class: "copy-buffer", readonly: true });
      ta.value = raw;
      document.body.append(ta);
      ta.select();
      document.execCommand("copy");
      ta.remove();
    }
    btn.textContent = "Copied";
    btn.classList.add("done");
    setTimeout(() => { btn.textContent = "Copy"; btn.classList.remove("done"); }, 1500);
  });
  return el("div", { class: "code-wrap" }, pre, btn);
}

// userText: the text of a user message. It stays plain text (not markdown), only the ``` blocks
// become colored code, so a pasted snippet reads well.
export function userText(text) {
  const parts = text.split(/^\s*```[^\n]*$/m);
  if (parts.length < 3) return document.createTextNode(text);
  const frag = document.createDocumentFragment();
  const tags = [...text.matchAll(/^\s*```([^\n]*)$/gm)].map((m) => m[1].trim());
  parts.forEach((part, i) => {
    const inCode = i % 2 === 1 && i < parts.length - 1; // an unclosed ``` stays text
    if (!inCode) {
      const t = part.replace(/^\n|\n$/g, "");
      if (t) frag.append(t);
      return;
    }
    const tag = tags[i - 1] || "";
    const code = el("code", {});
    const raw = part.replace(/^\n|\n$/g, "");
    highlightInto(code, raw, tag ? (languageFor("x." + tag) || tag) : null);
    frag.append(codeBlock(el("pre", { class: "md-pre" }, code), raw));
  });
  return frag;
}

// collapsible: a long block (pasted code, long message) is shown collapsed to `lines` lines, with "Show all"
// / "Show less" under it. total = how many lines it really has (for the label).
export function collapsible(node, lines, total) {
  node.classList.add("fold");
  node.style.setProperty("--fold-lines", lines);
  const btn = el("button", { type: "button", class: "fold-toggle" });
  const paint = () => {
    const open = node.classList.contains("open");
    btn.textContent = open ? "Show less" : `Show all · ${total} lines`;
    btn.setAttribute("aria-expanded", String(open));
  };
  btn.addEventListener("click", () => { node.classList.toggle("open"); paint(); });
  paint();
  return el("div", { class: "fold-wrap" }, node, btn);
}
