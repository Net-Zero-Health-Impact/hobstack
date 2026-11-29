import hljs from "../vendor/highlight/highlight.min.js";

// Above these limits we do not color: a huge diff or file must not block the page.
const MAX_LINES = 5000;
const MAX_BYTES = 500 * 1024;

// extension -> highlight.js language (only what exists in the "common" build)
const EXT = {
  php: "php", js: "javascript", mjs: "javascript", cjs: "javascript", jsx: "javascript",
  ts: "typescript", tsx: "typescript", go: "go", py: "python", rb: "ruby", java: "java",
  kt: "kotlin", swift: "swift", cs: "csharp", c: "c", h: "c", cpp: "cpp", hpp: "cpp", rs: "rust",
  sql: "sql", json: "json", yml: "yaml", yaml: "yaml", toml: "ini", ini: "ini", env: "ini",
  sh: "bash", bash: "bash", zsh: "bash", css: "css", scss: "scss", less: "less",
  html: "xml", htm: "xml", xml: "xml", svg: "xml", vue: "xml", svelte: "xml", twig: "xml",
  md: "markdown", diff: "diff", patch: "diff", lua: "lua", pl: "perl", r: "r",
};

// languageFor: the language by file name ("x.blade.php" -> php); null = unknown
export function languageFor(path) {
  const name = String(path || "").split(/[\\/]/).pop().toLowerCase();
  if (name === "dockerfile") return hljs.getLanguage("dockerfile") ? "dockerfile" : null;
  if (name === "makefile") return hljs.getLanguage("makefile") ? "makefile" : null;
  const ext = name.includes(".") ? name.split(".").pop() : "";
  const lang = Object.hasOwn(EXT, ext) ? EXT[ext] : null; // not "constructor", "__proto__" from Object.prototype
  return lang && hljs.getLanguage(lang) ? lang : null;
}

function tooBig(text) {
  if (text.length > MAX_BYTES) return true;
  let n = 0;
  for (let i = 0; i < text.length; i++) if (text.charCodeAt(i) === 10 && ++n > MAX_LINES) return true;
  return false;
}

// highlightInto: the colored text into it (highlight.js escapes the text; no HTML from the content gets in).
// language null = guessed among the common languages; text too large = plain text.
export function highlightInto(el, text, language) {
  text = String(text ?? "");
  if (tooBig(text)) { el.textContent = text; return; }
  try {
    const res = language && hljs.getLanguage(language)
      ? hljs.highlight(text, { language, ignoreIllegals: true })
      : hljs.highlightAuto(text);
    el.innerHTML = res.value;
    el.classList.add("hljs");
  } catch {
    el.textContent = text;
  }
}

// highlightLine: a single line of code (without the +/- prefix), as a fragment; unknown = plain text
export function highlightLine(text, language) {
  if (!language || !hljs.getLanguage(language) || text.length > 2000) return text;
  try {
    const t = document.createElement("template");
    t.innerHTML = hljs.highlight(text, { language, ignoreIllegals: true }).value;
    return t.content;
  } catch {
    return text;
  }
}
