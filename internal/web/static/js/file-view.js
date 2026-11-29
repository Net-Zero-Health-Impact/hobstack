import { api } from "./api.js";
import { el, toast } from "./ui.js";
import { highlightInto, languageFor } from "./highlight.js";
import { diffBlock } from "./changes.js";
import { statBadge } from "./md.js";

// copyText: the text to the clipboard, with a toast; without a clipboard (http without permission) the toast shows the text
export async function copyText(text) {
  try { await navigator.clipboard.writeText(text); toast(`Copied ${text}`, "ok"); } catch { toast(text); }
}

// openFileView: a modal with the file as it is now, the lines changed by the task marked on the margin,
// and a switch to Diff. It closes with Esc, with x or with a click outside.
// files: the files modified by the task and by sub-tasks ({ path, taskId, ref, added, removed, created });
// with more than one, their list (grouped by folders) appears on the left and you move between them without closing.
export async function openFileView({ taskId, subTaskId, path, files }) {
  const first = { path, taskId: subTaskId || taskId };
  let v;
  try {
    v = await fetchFile(taskId, first);
  } catch (err) {
    toast(err.message);
    return;
  }

  const list = (files || []).filter((f) => f.path);
  const same = (a, b) => a.path === b.path && (a.taskId || taskId) === (b.taskId || taskId);
  if (!list.some((f) => same(f, first))) list.unshift(first);

  const pathBox = el("span", { class: "change-path" });
  const badgeBox = el("span", {});
  const fileBody = el("div", { class: "fv-file" });
  const diffBody = el("div", { class: "fv-diff", hidden: true });
  let mode = "file";       // what the user chose; a deleted file is shown on Diff without changing the choice
  let forcedDiff = false;  // the current file no longer exists: Diff only
  const toggle = el("button", { type: "button", class: "btn small" }, "Diff");
  function applyMode() {
    const m = forcedDiff ? "diff" : mode;
    fileBody.hidden = m !== "file";
    diffBody.hidden = m !== "diff";
    toggle.textContent = m === "file" ? "Diff" : "File";
    toggle.disabled = forcedDiff;
  }
  toggle.addEventListener("click", () => { mode = mode === "file" ? "diff" : "file"; applyMode(); });
  let current = first;
  const copy = el("button", { type: "button", class: "btn small", onclick: () => copyText(current.path) }, "Copy path");

  // show: draws the file received from the server (File + Diff) and the header
  function show(f, v) {
    current = f;
    const lang = languageFor(f.path);
    let added = 0, removed = 0;
    for (const run of v.runs || []) for (const c of run.files || []) { added += c.added; removed += c.removed; }
    const cut = Math.max(f.path.lastIndexOf("/"), f.path.lastIndexOf("\\")) + 1;
    pathBox.replaceChildren(cut ? el("span", { class: "change-dir" }, f.path.slice(0, cut)) : "",
      el("span", { class: "change-name" }, f.path.slice(cut)));
    badgeBox.replaceChildren(statBadge({ added, removed }));
    box.setAttribute("aria-label", f.path);

    // the Diff view: the task's diffs per file, per run
    diffBody.replaceChildren();
    for (const run of v.runs || []) {
      diffBody.append(el("h4", { class: "change-run" }, `${run.agent || "?"} · ${new Date(run.at).toLocaleString()}`));
      for (const c of run.files || []) diffBody.append(diffBlock(c.path, c.hunks));
    }

    // the File view
    const note = (t) => el("p", { class: "hint" }, t);
    fileBody.replaceChildren();
    forcedDiff = !v.exists;
    if (!v.exists) {
      fileBody.append(note("The file no longer exists."));
    } else if (v.binary) {
      fileBody.append(note("Binary file: no preview. See Diff."));
    } else if (v.tooLarge) {
      fileBody.append(note("The file is larger than 1 MB: no preview. See Diff."));
    } else {
      fileBody.append(note(v.exact
        ? "Markers show this task's changes; the file may have changed since."
        : "This task's changes can't be placed on lines (a change was too large or had no line numbers); see Diff."));
      fileBody.append(codeWithMarkers(v.content, lang, v.exact ? v.markers : null));
    }
    applyMode();
    for (const [k, btn] of rows) {
      const on = same(k, f);
      btn.classList.toggle("on", on);
      if (on) btn.setAttribute("aria-current", "true"); else btn.removeAttribute("aria-current");
    }
    fileBody.scrollTop = diffBody.scrollTop = 0;
    fileBody.scrollLeft = diffBody.scrollLeft = 0;
    fileBody.querySelector(".fv-mark")?.scrollIntoView({ block: "center" });
  }

  // open: switches to another file in the list; an old response does not overwrite a new one
  let seq = 0;
  async function open(f) {
    if (same(f, current)) return;
    const my = ++seq;
    try {
      const nv = await fetchFile(taskId, f);
      if (my === seq) show(f, nv);
    } catch (err) {
      if (my === seq) toast(err.message);
    }
  }

  // the list on the left: one group per folder, the files under it
  const rows = [];
  let tree = null;
  if (list.length > 1) {
    const sorted = [...list].sort((a, b) => a.path.localeCompare(b.path));
    const groups = new Map();
    for (const f of sorted) {
      const cut = f.path.lastIndexOf("/") + 1;
      const dir = f.path.slice(0, cut);
      if (!groups.has(dir)) groups.set(dir, []);
      groups.get(dir).push(f);
    }
    const nodes = [];
    for (const [dir, fs] of groups) {
      if (dir) nodes.push(el("div", { class: "fv-tree-dir", title: dir }, dir));
      for (const f of fs) {
        const name = f.path.slice(f.path.lastIndexOf("/") + 1);
        const btn = el("button", { type: "button", class: "fv-tree-file" + (dir ? "" : " root"), title: f.path, onclick: () => open(f) },
          el("span", { class: "fv-tree-name" }, name),
          f.taskId && f.taskId !== taskId && f.ref ? el("span", { class: "modified-ref" }, f.ref) : null,
          f.shell ? shellTag() : null,
          f.commit ? commitTag() : null,
          f.added != null ? statBadge({ added: f.added, removed: f.removed, kind: f.created ? "create" : "edit" }) : null);
        rows.push([f, btn]);
        nodes.push(btn);
      }
    }
    tree = el("nav", { class: "fv-tree", "aria-label": "Changed files" },
      el("div", { class: "fv-tree-head" }, `Changed files · ${list.length}`), ...nodes);
  }

  const before = document.activeElement;
  const close = () => { overlay.remove(); document.removeEventListener("keydown", onKey, true); before?.focus?.(); };
  // capture: Esc closes only the file modal, and Tab does not reach the task modal's focus trap.
  // In the list, the up / down arrows move to the neighboring file.
  const onKey = (e) => {
    if (e.target?.closest?.(".ps-overlay")) return; // keys from the project switcher (Cmd/Ctrl+K)
    if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); close(); }
    else if (e.key === "Tab") e.stopPropagation();
    else if ((e.key === "ArrowDown" || e.key === "ArrowUp") && tree?.contains(document.activeElement)) {
      e.preventDefault();
      const i = rows.findIndex(([, b]) => b === document.activeElement);
      const next = rows[Math.min(rows.length - 1, Math.max(0, i + (e.key === "ArrowDown" ? 1 : -1)))];
      if (next) { next[1].focus(); open(next[0]); }
    }
  };
  const box = el("div", { class: "modal fv" + (tree ? " with-tree" : ""), role: "dialog", "aria-modal": "true" },
    el("div", { class: "fv-head" }, pathBox, badgeBox,
      el("span", { class: "fv-actions" }, toggle, copy,
        el("button", { type: "button", class: "modal-close", "aria-label": "Close", onclick: close }, "×"))),
    el("div", { class: "fv-main" }, tree, el("div", { class: "fv-content" }, fileBody, diffBody)));
  const overlay = el("div", { class: "modal-overlay fv-overlay", onclick: (e) => { if (e.target === overlay) close(); } }, box);
  document.addEventListener("keydown", onKey, true);
  document.body.append(overlay);
  show(first, v);
  rows.find(([f]) => same(f, first))?.[1].scrollIntoView({ block: "nearest" });
  box.tabIndex = -1;
  box.focus();
}

// fetchFile: GET /api/tasks/{id}/file for file f (of the task or of a sub-task)
function fetchFile(taskId, f) {
  const q = new URLSearchParams({ path: f.path });
  if (f.taskId && f.taskId !== taskId) q.set("task", String(f.taskId));
  return api(`/api/tasks/${taskId}/file?${q}`);
}

// codeWithMarkers: the colored code with line numbers and markers on the margin. We color all the text once
// (multi-line context stays correct), then cut the HTML into lines.
export function codeWithMarkers(text, lang, markers) {
  const tmp = el("code", {});
  highlightInto(tmp, text, lang);
  const lines = splitHighlighted(tmp);
  const kind = new Map();
  for (const n of markers?.added || []) kind.set(n, "added");
  for (const n of markers?.modified || []) kind.set(n, "modified");
  const deleted = new Set(markers?.deleted || []);
  const rows = el("div", { class: "fv-code" });
  const frag = document.createDocumentFragment();
  lines.forEach((html, i) => {
    const n = i + 1;
    const k = kind.get(n);
    const row = el("div", { class: "fv-line" + (k ? ` fv-mark fv-${k}` : "") + (deleted.has(n) ? " fv-del-before" : "") },
      el("span", { class: "fv-num" }, String(n)),
      el("span", { class: "fv-gutter" }));
    const code = el("span", { class: "fv-text hljs" });
    code.innerHTML = html || " "; // html comes from highlight.js (already escaped), or the empty line
    row.append(code);
    frag.append(row);
  });
  if (deleted.has(lines.length + 1)) frag.append(el("div", { class: "fv-line fv-mark fv-del-before fv-end" }, el("span", { class: "fv-num" }, ""), el("span", { class: "fv-gutter" })));
  rows.append(frag);
  return rows;
}

// splitHighlighted: splits the colored HTML into lines, closing and reopening the <span>s
// open at the end of each line (a multi-line comment stays colored).
function splitHighlighted(code) {
  const out = [];
  let cur = "";
  const open = [];
  const walk = (node) => {
    for (const ch of node.childNodes) {
      if (ch.nodeType === Node.TEXT_NODE) {
        const parts = ch.textContent.split("\n");
        parts.forEach((p, i) => {
          if (i > 0) {
            out.push(cur + "</span>".repeat(open.length));
            cur = open.map((c) => `<span class="${c}">`).join("");
          }
          cur += p.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
        });
      } else if (ch.nodeType === Node.ELEMENT_NODE) {
        const cls = ch.getAttribute("class") || "";
        open.push(cls);
        cur += `<span class="${cls}">`;
        walk(ch);
        open.pop();
        cur += "</span>";
      }
    }
  };
  walk(code);
  out.push(cur);
  if (out.length > 1 && out[out.length - 1] === "") out.pop(); // the file's last "\n"
  return out;
}

// commitTag: the "commit" label on a file only committed on the task (the change had already been made, by another task)
export function commitTag() {
  return el("span", { class: "shell-tag", title: "Committed on this task: the change itself was already in the folder when the run started (usually made by another task). The diff is what the commit added." }, "commit");
}

// shellTag: the "shell" label on a file changed through the shell (found from git, not from Edit / Write)
export function shellTag() {
  return el("span", { class: "shell-tag", title: "Changed through the shell, not with Edit or Write: found by comparing git before and after the run. Another agent working in the same folder at the same time could also have made it." }, "shell");
}
