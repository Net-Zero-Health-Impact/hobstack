import { el, clock } from "./ui.js";
import { highlightLine, languageFor } from "./highlight.js";

// hunkHeader: "@@ -a,b +c,d @@"; missing when the line numbers are not known (fallback without structuredPatch)
function hunkHeader(h) {
  if (!h.oldStart && !h.newStart) return null;
  return el("div", { class: "diff-line diff-hunk" }, `@@ -${h.oldStart},${h.oldLines} +${h.newStart},${h.newLines} @@`);
}

// lineNode: a diff line; the prefix (+, -, space) stays separate, the code after it is colored by language
function lineNode(text, lang) {
  const c = text[0];
  const cls = c === "+" ? "diff-add" : c === "-" ? "diff-del" : c === "\\" ? "diff-meta" : "diff-ctx";
  if (text === "") return el("div", { class: `diff-line ${cls}` }, " ");
  if (c === "\\") return el("div", { class: `diff-line ${cls}` }, text);
  return el("div", { class: `diff-line ${cls}` }, el("span", { class: "diff-sign" }, c), highlightLine(text.slice(1), lang));
}

// diffBlock: a file's diff (its hunks), colored by the path's extension. The lines are added in a
// loop (no spread: a diff of 150k+ lines would overflow the stack). Also used by the file modal.
export function diffBlock(path, hunks) {
  const lang = languageFor(path);
  const frag = document.createDocumentFragment();
  for (const h of hunks || []) {
    const head = hunkHeader(h);
    if (head) frag.append(head);
    for (const line of h.lines || []) frag.append(lineNode(line, lang));
  }
  const d = el("div", { class: "diff" });
  d.append(frag);
  return d;
}

// commandsView: the "Commands" tab of a task: the commands run, per run. The modified files
// are in the summary above the tabs and in the file modal (with the diffs).
// Returns { el, show(data) -> the number of commands, error(msg) }; data = the response of GET /api/tasks/{id}/changes.
export function commandsView() {
  const root = el("div", { class: "changes" }, el("p", { class: "hint" }, "Loading..."));

  function runNode(run) {
    const n = run.commands.length;
    return el("section", { class: "change-group" },
      el("h4", { class: "change-run" }, [run.agent || "?", clock(run.at), `${n} ${n === 1 ? "command" : "commands"}`].join(" · ")),
      el("div", { class: "change-cmds" },
        el("ul", {}, ...run.commands.map((c) => el("li", {},
          el("span", { class: "cmd-text" }, c.text),
          c.ok ? null : el("span", { class: "cmd-failed" }, "failed"))))));
  }

  return {
    el: root,
    show(data) {
      const runs = (data.runs || []).filter((r) => (r.commands || []).length);
      if (!runs.length) {
        root.replaceChildren(el("p", { class: "hint" }, "No commands run on this task."));
        return 0;
      }
      root.replaceChildren(...runs.map(runNode));
      return runs.reduce((n, r) => n + r.commands.length, 0);
    },
    error(msg) {
      root.replaceChildren(el("p", { class: "hint" }, msg));
    },
  };
}
