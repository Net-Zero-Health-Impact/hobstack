import { api } from "./api.js";
import { el, toast } from "./ui.js";
import { diffBlock } from "./changes.js";
import { statBadge } from "./md.js";
import { highlightInto, languageFor } from "./highlight.js";

// Shared pieces for skills brought in from outside (Add skill and the item page): the source text,
// the list of prepared files with preview, the line diff and the Update window.
// Names, paths and content come from outside (GitHub / skills.sh / local files): only through el() / textContent
// (highlight.js escapes the text itself).

// shortRef: the first 7 characters of a sha (commit or local fingerprint)
export const shortRef = (ref) => String(ref || "").slice(0, 7);

// sourceText: "anthropics/skills @ 1ed29a0" (github), "claude.ai", "Plugin: superpowers 6.4.1"
export function sourceText(src) {
  if (!src) return "";
  if (src.kind === "github") return `${src.label || src.repo}${src.ref ? " @ " + shortRef(src.ref) : ""}`;
  return src.label || src.kind;
}

// githubURL: the folder's page on GitHub, at the given commit (or the default branch); null for a repo that
// does not have the owner/repo shape (the data comes from outside: no links to anything else)
const REPO_RE = /^[A-Za-z0-9._-]+\/[A-Za-z0-9._-]+$/;
export function githubURL(repo, path, ref) {
  if (!REPO_RE.test(String(repo || ""))) return null;
  const base = `https://github.com/${repo}`;
  if (!path && !ref) return base;
  return `${base}/tree/${ref || "HEAD"}/${path || ""}`.replace(/\/$/, "");
}

// sourceNode: the source text, with a link to GitHub when applicable
export function sourceNode(src) {
  const href = src?.kind === "github" ? githubURL(src.repo, src.path, src.ref) : null;
  if (!href) return el("span", {}, sourceText(src));
  return el("a", { href, target: "_blank", rel: "noopener noreferrer" }, sourceText(src));
}

// sizeText: 512 B / 1.2 KB / 3.4 MB
export function sizeText(n) {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1).replace(/\.0$/, "")} KB`;
  return `${(n / 1024 / 1024).toFixed(1).replace(/\.0$/, "")} MB`;
}

const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;
export { plural };

// dropToken: the preparation is no longer needed (window closed); errors do not matter, the server deletes it anyway in 30 min
export function dropToken(token) {
  if (token) api(`/api/library/skills/prepare/${encodeURIComponent(token)}`, { method: "DELETE" }).catch(() => {});
}

// preparedFiles: the list of prepared files (size, "script", "sensitive") + the preview of the chosen file.
// The preview comes from GET /api/library/skills/prepare/{token}/file?path=, colored by extension.
export function preparedFiles(token, files) {
  const preview = el("pre", { class: "md-pre skill-preview", hidden: true });
  const previewHead = el("div", { class: "skill-preview-head", hidden: true });
  let current = null;
  let seq = 0;
  const rows = files.map((f) => {
    const btn = el("button", { type: "button", class: "skill-file", "aria-pressed": "false" },
      el("span", { class: "skill-file-path mono" }, f.path),
      f.script ? el("span", { class: "mcp-badge req" }, "script") : null,
      f.sensitive ? el("span", { class: "mcp-badge warn" }, "sensitive") : null,
      el("span", { class: "skill-file-size muted" }, sizeText(f.size)));
    btn.addEventListener("click", () => show(f, btn));
    return btn;
  });
  async function show(f, btn) {
    if (current === btn) { // the second click closes the preview
      current = null;
      btn.setAttribute("aria-pressed", "false");
      preview.hidden = previewHead.hidden = true;
      return;
    }
    current?.setAttribute("aria-pressed", "false");
    current = btn;
    btn.setAttribute("aria-pressed", "true");
    const my = ++seq;
    previewHead.hidden = preview.hidden = false;
    previewHead.replaceChildren(el("span", { class: "mono" }, f.path));
    preview.classList.remove("hljs");
    preview.textContent = "Loading…";
    try {
      const res = await fetch(`/api/library/skills/prepare/${encodeURIComponent(token)}/file?path=${encodeURIComponent(f.path)}`);
      const text = await res.text();
      if (my !== seq) return;
      if (!res.ok) {
        let msg = text;
        try { msg = JSON.parse(text).error || text; } catch { /* plain text */ }
        preview.textContent = res.status === 413 ? "This file is too large to preview." : (msg || "Cannot show this file.");
        return;
      }
      if (text.slice(0, 8192).includes("\0")) { preview.textContent = "Binary file: no preview."; return; }
      highlightInto(preview, text, languageFor(f.path));
    } catch (err) {
      if (my === seq) preview.textContent = err.message;
    }
  }
  return el("div", { class: "skill-files-box" }, el("div", { class: "skill-files" }, rows), previewHead, preview);
}

// ---------- line diff ----------

const CONTEXT = 3; // lines of context around a change, as in git
const MAX_CELLS = 4_000_000; // above this (after removing the common start and end) we no longer search for the LCS

const linesOf = (t) => {
  if (!t) return [];
  const l = String(t).split("\n");
  if (l[l.length - 1] === "") l.pop();
  return l;
};

// lineOps: the operations [" "|"-"|"+", line] between a and b (LCS on lines; a middle that is too big = delete all + add all)
function lineOps(a, b) {
  let pre = 0;
  while (pre < a.length && pre < b.length && a[pre] === b[pre]) pre++;
  let suf = 0;
  while (suf < a.length - pre && suf < b.length - pre && a[a.length - 1 - suf] === b[b.length - 1 - suf]) suf++;
  const A = a.slice(pre, a.length - suf);
  const B = b.slice(pre, b.length - suf);
  const ops = a.slice(0, pre).map((x) => [" ", x]);
  const n = A.length, m = B.length;
  if (n * m > MAX_CELLS) {
    for (const x of A) ops.push(["-", x]);
    for (const x of B) ops.push(["+", x]);
  } else {
    // lcs[i*(m+1)+j] = the LCS length for A[i:] and B[j:]
    const w = m + 1;
    const lcs = new Uint32Array((n + 1) * w);
    for (let i = n - 1; i >= 0; i--) {
      for (let j = m - 1; j >= 0; j--) {
        lcs[i * w + j] = A[i] === B[j] ? lcs[(i + 1) * w + j + 1] + 1 : Math.max(lcs[(i + 1) * w + j], lcs[i * w + j + 1]);
      }
    }
    let i = 0, j = 0;
    while (i < n && j < m) {
      if (A[i] === B[j]) { ops.push([" ", A[i]]); i++; j++; }
      else if (lcs[(i + 1) * w + j] >= lcs[i * w + j + 1]) ops.push(["-", A[i++]]);
      else ops.push(["+", B[j++]]);
    }
    while (i < n) ops.push(["-", A[i++]]);
    while (j < m) ops.push(["+", B[j++]]);
  }
  for (const x of a.slice(a.length - suf)) ops.push([" ", x]);
  return ops;
}

// textHunks: the hunks in diffBlock's form ({oldStart, oldLines, newStart, newLines, lines: ["+x", "-y", " z"]})
export function textHunks(before, after) {
  const ops = lineOps(linesOf(before), linesOf(after));
  const hunks = [];
  let cur = null;
  let lastChange = -Infinity;
  let oldNo = 0, newNo = 0; // the lines before the current position
  // the positions (oldNo, newNo) before each operation, so a hunk can start with context
  const at = ops.map(([op]) => {
    const pos = [oldNo, newNo];
    if (op !== "+") oldNo++;
    if (op !== "-") newNo++;
    return pos;
  });
  ops.forEach(([op], k) => {
    if (op === " ") return;
    if (cur && k - lastChange <= CONTEXT * 2) {
      for (let x = lastChange + 1; x < k; x++) cur.lines.push(" " + ops[x][1]);
    } else {
      if (cur) closeHunk(cur, ops, lastChange);
      const from = Math.max(0, k - CONTEXT);
      cur = { oldStart: at[from][0] + 1, newStart: at[from][1] + 1, lines: [] };
      for (let x = from; x < k; x++) cur.lines.push(" " + ops[x][1]);
      hunks.push(cur);
    }
    cur.lines.push(op + ops[k][1]);
    lastChange = k;
  });
  if (cur) closeHunk(cur, ops, lastChange);
  return hunks;
}

function closeHunk(h, ops, last) {
  for (let x = last + 1; x < Math.min(ops.length, last + 1 + CONTEXT); x++) h.lines.push(" " + ops[x][1]);
  h.oldLines = h.lines.filter((l) => l[0] !== "+").length;
  h.newLines = h.lines.filter((l) => l[0] !== "-").length;
  // a file that is empty on one side: git writes -0,0 (not -1,0)
  if (!h.oldLines) h.oldStart = Math.max(0, h.oldStart - 1);
  if (!h.newLines) h.newStart = Math.max(0, h.newStart - 1);
}

const MAX_DIFF_LINES = 3000; // above this per file we show only the start

// capHunks: the first MAX_DIFF_LINES lines of the hunks; more = how many lines were left out
function capHunks(hunks) {
  let left = MAX_DIFF_LINES, more = 0;
  const out = [];
  for (const h of hunks) {
    if (left <= 0) { more += h.lines.length; continue; }
    if (h.lines.length <= left) { out.push(h); left -= h.lines.length; continue; }
    out.push({ ...h, lines: h.lines.slice(0, left) });
    more += h.lines.length - left;
    left = 0;
  }
  return { hunks: out, more };
}

const CHANGE = { added: "added", removed: "removed", modified: "modified", mode: "mode changed" };

// diffNode: a file's diff, cut at MAX_DIFF_LINES lines, with a note for the rest
function diffNode(path, hunks) {
  const { hunks: shown, more } = capHunks(hunks);
  return [diffBlock(path, shown), more ? el("p", { class: "hint skill-diff-cut" }, `Diff truncated: ${more} more ${more === 1 ? "line" : "lines"}.`) : null];
}

// diffList: the list of changes per file (the first 3 open), each with its diff; sensitive = the paths in the
// new version marked "sensitive" (they get the label, as in the list at install)
export function diffList(diff, sensitive = new Set()) {
  if (!diff?.length) {
    return el("p", { class: "hint" }, "No file changes. Only the source reference moved.");
  }
  return el("div", { class: "skill-diff" }, diff.map((d, i) => {
    let added = 0, removed = 0;
    let hunks = null;
    if (!d.binary && !d.tooLarge && d.change !== "mode") {
      hunks = textHunks(d.before || "", d.after || "");
      for (const h of hunks) for (const l of h.lines) { if (l[0] === "+") added++; else if (l[0] === "-") removed++; }
    }
    const note = d.change === "mode" ? "The executable bit changed; the content is the same."
      : d.binary ? "Binary file: no diff." : d.tooLarge ? "Too large to show the diff." : null;
    const body = el("div", { class: "change-body", hidden: i >= 3 },
      note ? el("p", { class: "hint" }, note) : null,
      hunks ? (hunks.length ? diffNode(d.path, hunks)
        : el("p", { class: "hint" }, d.before || d.after ? "Only the newline at the end of the file changed." : "Empty file.")) : null);
    const btn = el("button", { type: "button", class: "change-file", "aria-expanded": String(i < 3) },
      el("span", { class: "change-path" }, d.path),
      el("span", { class: `skill-change ${d.change}` }, CHANGE[d.change] || d.change),
      sensitive.has(d.path) ? el("span", { class: "mcp-badge warn" }, "sensitive") : null,
      hunks ? statBadge({ added, removed }) : null);
    btn.addEventListener("click", () => {
      body.hidden = !body.hidden;
      btn.setAttribute("aria-expanded", String(!body.hidden));
    });
    return el("div", { class: "change" }, btn, body);
  }));
}

// ---------- the Update window (the item page) ----------

// updateDialog: prepares the new version from the source, shows the differences and installs it on confirmation.
// onDone(item) receives the item with the new version.
export async function updateDialog(item, button, onDone) {
  const label = button.textContent;
  button.disabled = true;
  button.classList.add("busy");
  button.textContent = "Preparing…";
  let prep;
  try {
    prep = await api(`/api/library/items/${item.id}/source/prepare`, { method: "POST" });
  } catch (err) {
    toast(err.message);
    return;
  } finally {
    button.disabled = false;
    button.classList.remove("busy");
    button.textContent = label;
  }
  let busy = false;
  let left = false; // page left: when a request in progress ends, the window closes itself
  let token = prep.token; // "" after it was used or expired
  const err = el("p", { class: "mcp-dlg-error", role: "alert", hidden: true });
  const onKey = (e) => { if (e.key === "Escape") close(); };
  const close = () => {
    if (busy) return;
    overlay.remove();
    document.removeEventListener("keydown", onKey);
    dropToken(token);
    token = "";
  };
  const diff = prep.diff || [];
  const files = prep.files || [];
  const counts = ["added", "modified", "removed", "mode"].map((c) => [c, diff.filter((d) => d.change === c).length]).filter(([, n]) => n);
  // new, changed or turned-into scripts (the executable bit appears as "mode"): any file in the diff,
  // except the deleted ones, that is a script in the new version. An unchanged file does not appear in the diff.
  const scriptNow = new Set(files.filter((f) => f.script).map((f) => f.path));
  const scripts = diff.filter((d) => d.change !== "removed" && scriptNow.has(d.path));
  // files with possible secrets added or changed: the same warning as at install
  const sensitiveNow = new Set(files.filter((f) => f.sensitive).map((f) => f.path));
  const secrets = diff.some((d) => d.change !== "removed" && sensitiveNow.has(d.path));
  const goLabel = `Update to ${shortRef(prep.source?.ref)}`;
  const body = el("div", { class: "lib-form-body" });
  const foot = el("div", { class: "lib-form-foot" });
  const btn = (text, cls, onclick) => el("button", { type: "button", class: "btn " + cls, onclick }, text);
  const diffNode = diffList(diff, sensitiveNow);

  function form() {
    body.replaceChildren(
      el("h2", {}, `Update ${item.name}`),
      el("p", { class: "skill-src-line" }, "From ", sourceNode(item.source), " to ",
        el("span", { class: "mono" }, shortRef(prep.source?.ref))),
      err,
      el("p", { class: "hint" }, counts.length
        ? counts.map(([c, n]) => `${n} ${CHANGE[c]}`).join(" · ") + ` · ${plural(files.length, "file", "files")} in the new version`
        : "Nothing changed in the files."),
      secrets ? el("p", { class: "skill-warn", role: "note" },
        "This skill includes files that may hold secrets (.env, keys). Check them before updating.") : null,
      diffNode,
      el("p", { class: "hint" }, "Projects that installed it can move to the new version in Instructions › Library, like with any new Library version."));
    const go = btn(goLabel, "primary", () => { if (scripts.length) confirmStep(); else send(go); });
    go.disabled = !token;
    foot.replaceChildren(btn("Cancel", "ghost", close), el("span", { class: "grow" }), go);
  }

  // confirmStep: as at install, scripts that agents can run ask for confirmation
  function confirmStep() {
    body.replaceChildren(
      el("h2", {}, `Update ${item.name}`),
      el("p", { class: "mcp-confirm" }, `This update adds or changes ${plural(scripts.length, "script", "scripts")} that agents can run. Update?`),
      el("ul", { class: "skill-script-list" }, scripts.map((d) => el("li", { class: "mono" }, d.path))));
    const go = btn(goLabel, "primary", () => send(go));
    foot.replaceChildren(btn("Back", "ghost", () => form()), el("span", { class: "grow" }), go);
    go.focus();
  }

  async function send(go) {
    busy = true;
    err.hidden = true;
    foot.querySelectorAll("button").forEach((b) => { b.disabled = true; });
    go.classList.add("busy");
    go.textContent = "Updating…";
    try {
      const it = await api(`/api/library/items/${item.id}/source/update`, { method: "POST", body: { token } });
      token = "";
      busy = false;
      toast(`${it.name} updated to v${it.version?.version || ""}`, "ok");
      close();
      if (!left) onDone?.(it);
    } catch (e) {
      busy = false;
      if (left) { toast(e.message); close(); return; } // close() also deletes the preparation
      // the preparation is no longer good: only Cancel. We delete it now (409 = the server still holds it)
      if (e.status === 410 || e.status === 409) { dropToken(token); token = ""; }
      err.textContent = e.message;
      err.hidden = false;
      form();
    }
  }

  const box = el("div", { class: "modal lib-form mcp-dialog skill-dialog", role: "dialog", "aria-modal": "true", "aria-label": `Update ${item.name}` }, body, foot);
  const overlay = el("div", { class: "modal-overlay", onclick: (e) => { if (e.target === overlay) close(); } }, box);
  form();
  document.addEventListener("keydown", onKey);
  document.body.append(overlay);
  foot.querySelector(".btn.primary")?.focus();
  // on leaving the page: the window closes now, or at the end of the request in progress
  return () => { left = true; close(); };
}
