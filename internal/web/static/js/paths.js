import { api } from "./api.js";
import { toast } from "./ui.js";
import { revealLabel } from "./open-file.js";
import { isMac, modKey } from "./code-explorer.js";

// Paths in chat messages become clickable: a code file opens in the code explorer at the line in the
// path (Checkout.tsx:42), Cmd/Ctrl+click shows it in Finder / Explorer; the rest (folders, ignored files) = Finder.
// The candidates are marked first (text that looks like a path), then the server says which exist in the project: only
// those become links. Code blocks (```), links and buttons stay untouched.

const TOKEN = /[^\s"'`<>()[\]{},;|]+/g;
// path with "/" (or "\" on Windows), optional :line(:column) or :line-line
const WITH_DIR = /^(~[\\/]|[\\/]|\.{1,2}[\\/]|[A-Za-z]:\\)?([\w.@+-]+[\\/])+[\w.@+-]*[\w@+-](:\d+([-:]\d+)?)?$/;
// only a file name with an extension (Checkout.tsx, README.md:12)
const BARE_FILE = /^[\w@+-][\w.@+-]*\.[A-Za-z][A-Za-z0-9]{1,7}(:\d+([-:]\d+)?)?$/;
// ~/.zshrc, ./build.sh: a single name after ~/ or ./
const PREFIXED = /^(~|\.{1,2})[\\/][\w.@+-]+(:\d+([-:]\d+)?)?$/;
// hidden files (.env.example, .gitignore) and folders written with / at the end (src/, web/public/)
const DOTFILE = /^\.[\w-][\w.@+-]*$/;
const DIR = /^([\w.@+-]+[\\/])+$/;

export function looksLikePath(t) {
  if (t.includes("://") || t.length < 3 || t.length > 400) return false;
  return WITH_DIR.test(t) || BARE_FILE.test(t) || PREFIXED.test(t) || DOTFILE.test(t) || DIR.test(t);
}

// clean: removes the trailing punctuation ("App.tsx." -> "App.tsx", "src/:" -> "src/") and the @ in front
function clean(t) {
  return t.replace(/^@/, "").replace(/[.,:;!?*]+$/, "");
}

// markPaths: wraps the candidates in root in <span class="path-cand" data-path>; returns the spans
export function markPaths(root) {
  const out = [];
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT, {
    acceptNode: (n) => (n.parentElement?.closest("pre, a, button, .md-pre, .path-cand, .msg-meta")
      ? NodeFilter.FILTER_REJECT : NodeFilter.FILTER_ACCEPT),
  });
  const texts = [];
  for (let n = walker.nextNode(); n; n = walker.nextNode()) texts.push(n);
  for (const node of texts) {
    const text = node.textContent;
    const parts = [];
    let last = 0;
    for (const m of text.matchAll(TOKEN)) {
      const raw = m[0];
      const path = clean(raw);
      if (!looksLikePath(path)) continue;
      const start = m.index + raw.indexOf(path);
      parts.push(document.createTextNode(text.slice(last, start)));
      const span = document.createElement("span");
      span.className = "path-cand";
      span.dataset.path = path;
      span.textContent = path;
      parts.push(span);
      out.push(span);
      last = start + path.length;
    }
    if (!parts.length) continue;
    parts.push(document.createTextNode(text.slice(last)));
    node.replaceWith(...parts);
  }
  return out;
}

// linesOf: the lines from "Checkout.tsx:42", ":42:7" (column ignored) or ":64-68" (range)
function linesOf(path) {
  const m = path.match(/:(\d+)(?:([-:])(\d+))?$/);
  if (!m) return { line: 0, to: 0 };
  const line = Number(m[1]);
  const to = m[2] === "-" ? Math.max(line, Number(m[3])) : line;
  return { line, to };
}

// pathLinker: remembers what the server answered (per chat) and gathers the requests from the messages added at once
// onCode({ folder, path, line }): opens the code explorer (missing = Finder only)
export function pathLinker(projectId, agentId, onCode) {
  const known = new Map(); // path -> { dir } | null (does not exist)
  let pending = [];
  let timer = null;

  function activate(span, info) {
    span.classList.add("path-link");
    span.tabIndex = 0;
    span.setAttribute("role", "button");
    const code = onCode && info.file ? { project: info.project, folder: info.folder, path: info.file, ...linesOf(span.dataset.path) } : null;
    const finder = info.dir ? "Open this folder" : revealLabel();
    span.title = code ? `Open in the code viewer (${isMac ? "\u2318-click" : "Ctrl+click"}: ${finder})` : finder;
    const go = async (e) => {
      e.preventDefault();
      e.stopPropagation();
      if (code && !modKey(e)) { onCode(code); return; }
      try {
        await api(`/api/projects/${projectId}/reveal`, { method: "POST", body: { path: span.dataset.path, agent: agentId() } });
      } catch (err) { toast(err.message); }
    };
    span.addEventListener("click", go);
    span.addEventListener("keydown", (e) => { if (e.key === "Enter") go(e); });
  }

  async function flush() {
    timer = null;
    const spans = pending;
    pending = [];
    const ask = [...new Set(spans.map((s) => s.dataset.path).filter((p) => !known.has(p)))];
    if (ask.length) {
      try {
        const res = await api(`/api/projects/${projectId}/paths`, { method: "POST", body: { paths: ask, agent: agentId() } });
        for (const p of ask) known.set(p, res.found?.[p] || null);
      } catch { return; } // no links; the text stays
    }
    for (const s of spans) {
      const info = known.get(s.dataset.path);
      if (info && s.isConnected) activate(s, info);
    }
  }

  return {
    // link(node): looks for paths in a message's node
    link(node) {
      const spans = markPaths(node);
      if (!spans.length) return;
      pending.push(...spans);
      if (!timer) timer = setTimeout(flush, 30);
    },
    reset() { known.clear(); },
  };
}
