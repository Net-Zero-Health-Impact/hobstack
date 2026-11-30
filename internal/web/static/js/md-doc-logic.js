// md-doc-logic.js: Markdown for documents (README, specs) as a tree of plain objects, no DOM; md-doc.js draws it.
// The chat keeps its own minimal md.js. This one knows: ATX / setext headings, paragraphs (hard breaks), fenced and
// indented code, quotes, bullet / ordered / task lists (nested), tables (alignment), horizontal rules, front matter,
// HTML blocks (only their text and <img> survive), reference links; inline: code, strong, em, del, links, images,
// autolinks, bare urls, escapes, <br>. Raw HTML never becomes HTML: md-doc.js builds everything as text nodes.
//
// Blocks: {type:"heading", level, inline} {type:"para", inline} {type:"code", lang, text} {type:"quote", blocks}
// {type:"list", ordered, start, items:[{task: null|true|false, blocks}]} {type:"hr"}
// {type:"table", align:[null|"left"|"center"|"right"], head:[inline], rows:[[inline]]}
// {type:"frontmatter", text} {type:"html", images:[{src, alt}], text}
// Inline: {t:"text", v} {t:"code", v} {t:"strong"|"em"|"del", c} {t:"link", href, c} {t:"image", src, alt} {t:"br"}

const FENCE = /^( {0,3})(`{3,}|~{3,})\s*([^`\s]*).*$/;
const ATX = /^ {0,3}(#{1,6})(?:[ \t]+(.*?))?(?:[ \t]+#+)?[ \t]*$/;
const HR = /^ {0,3}([-*_])(?:[ \t]*\1){2,}[ \t]*$/;
const QUOTE = /^ {0,3}>/;
const BULLET = /^( {0,3}|\s*)([-*+]|\d{1,9}[.)])([ \t]+|$)(.*)$/;
const REF = /^ {0,3}\[([^\]]+)\]:[ \t]*<?([^\s>]+)>?(?:[ \t]+(?:"[^"]*"|'[^']*'|\([^)]*\)))?[ \t]*$/;
const HTML_START = /^ {0,3}<\/?[a-zA-Z][\w-]*(?:\s|\/?>|$)/;

const indentOf = (l) => l.length - l.trimStart().length;
const normRef = (s) => s.trim().replace(/\s+/g, " ").toLowerCase();

// parseDoc: the whole text -> { blocks }
export function parseDoc(text) {
  let lines = String(text || "").replace(/\r\n?/g, "\n").split("\n")
    .map((l) => l.replace(/^\t+/, (t) => "    ".repeat(t.length))); // leading tabs = 4 spaces
  const out = [];
  // front matter: --- ... --- at the very top
  if (lines[0] === "---") {
    const end = lines.indexOf("---", 1);
    if (end > 0 && end < 200) {
      out.push({ type: "frontmatter", text: lines.slice(1, end).join("\n") });
      lines = lines.slice(end + 1);
    }
  }
  // reference definitions anywhere (outside code fences) are taken out first, so a link may come before its definition
  const refs = new Map();
  let fence = null;
  lines = lines.filter((l) => {
    const f = FENCE.exec(l);
    if (fence) { if (f && f[2][0] === fence[0] && f[2].length >= fence.length && !f[3]) fence = null; return true; }
    if (f) { fence = f[2]; return true; }
    const m = REF.exec(l);
    if (m && indentOf(l) < 4) {
      if (!refs.has(normRef(m[1]))) refs.set(normRef(m[1]), m[2]);
      return false;
    }
    return true;
  });
  out.push(...blocks(lines, refs));
  return { blocks: out };
}

// startsBlock: a line that ends a paragraph
function startsBlock(l) {
  return FENCE.test(l) || ATX.test(l) || HR.test(l) || QUOTE.test(l) || (BULLET.test(l) && indentOf(l) < 4);
}

function isDelimRow(l) {
  return /^[\s|:-]+$/.test(l) && l.includes("-") && l.includes("|");
}

function blocks(lines, refs) {
  const out = [];
  let i = 0;
  const n = lines.length;
  while (i < n) {
    const line = lines[i];
    if (!line.trim()) { i++; continue; }
    let m;

    if ((m = FENCE.exec(line))) {
      const fence = m[2], indent = m[1].length, lang = (m[3] || "").toLowerCase();
      const body = [];
      i++;
      while (i < n) {
        const f = FENCE.exec(lines[i]);
        if (f && f[2][0] === fence[0] && f[2].length >= fence.length && !f[3] && !lines[i].trim().slice(f[2].length).trim()) break;
        body.push(lines[i].slice(Math.min(indent, indentOf(lines[i]))));
        i++;
      }
      i++; // the closing fence (or the end)
      out.push({ type: "code", lang, text: body.join("\n") });
      continue;
    }

    if (indentOf(line) >= 4) { // indented code
      const body = [];
      while (i < n && (!lines[i].trim() || indentOf(lines[i]) >= 4)) body.push(lines[i++].slice(4));
      while (body.length && !body[body.length - 1].trim()) body.pop();
      out.push({ type: "code", lang: "", text: body.join("\n") });
      continue;
    }

    if ((m = ATX.exec(line))) {
      out.push({ type: "heading", level: m[1].length, inline: parseInline(m[2] || "", refs) });
      i++;
      continue;
    }

    if (HR.test(line)) { out.push({ type: "hr" }); i++; continue; }

    if (QUOTE.test(line)) {
      const inner = [];
      while (i < n && lines[i].trim()) {
        inner.push(QUOTE.test(lines[i]) ? lines[i].replace(/^ {0,3}> ?/, "") : lines[i]);
        i++;
      }
      out.push({ type: "quote", blocks: blocks(inner, refs) });
      continue;
    }

    if (BULLET.test(line)) { i = list(lines, i, refs, out); continue; }

    if (/^ {0,3}<!--/.test(line)) { // an HTML comment: dropped
      while (i < n && !lines[i].includes("-->")) i++;
      i++;
      continue;
    }

    if (HTML_START.test(line)) {
      const body = [];
      while (i < n && lines[i].trim()) body.push(lines[i++]);
      const h = htmlBlock(body.join("\n"));
      if (h.images.length || h.text) out.push(h);
      continue;
    }

    if (line.includes("|") && i + 1 < n && isDelimRow(lines[i + 1])) {
      const align = splitRow(lines[i + 1]).map((c) => {
        const s = c.trim();
        return s.startsWith(":") && s.endsWith(":") ? "center" : s.endsWith(":") ? "right" : s.startsWith(":") ? "left" : null;
      });
      const cols = align.length;
      const fit = (cells) => {
        const row = cells.slice(0, cols);
        while (row.length < cols) row.push("");
        return row.map((c) => parseInline(c.trim(), refs));
      };
      const head = fit(splitRow(line));
      i += 2;
      const rows = [];
      while (i < n && lines[i].trim() && lines[i].includes("|")) rows.push(fit(splitRow(lines[i++])));
      out.push({ type: "table", align, head, rows });
      continue;
    }

    // a paragraph, maybe a setext heading
    const body = [line.trim()];
    i++;
    let level = 0;
    while (i < n && lines[i].trim()) {
      if (/^ {0,3}=+\s*$/.test(lines[i])) { level = 1; i++; break; }
      if (/^ {0,3}-+\s*$/.test(lines[i])) { level = 2; i++; break; }
      if (startsBlock(lines[i])) break;
      body.push(lines[i].replace(/^\s+/, ""));
      i++;
    }
    const inline = parseInline(body.join("\n"), refs);
    out.push(level ? { type: "heading", level, inline } : { type: "para", inline });
  }
  return out;
}

// list: the list starting at lines[i]; returns the index after it
function list(lines, i, refs, out) {
  const n = lines.length;
  const first = BULLET.exec(lines[i]);
  const ordered = /\d/.test(first[2]);
  const mark = ordered ? first[2].slice(-1) : first[2];
  const baseIndent = indentOf(lines[i]);
  const items = [];
  while (i < n) {
    const m = BULLET.exec(lines[i]);
    if (!m || HR.test(lines[i]) || /\d/.test(m[2]) !== ordered || (ordered ? m[2].slice(-1) : m[2]) !== mark
      || indentOf(lines[i]) > baseIndent + 1) break;
    const markerIndent = indentOf(lines[i]);
    const content = markerIndent + m[2].length + (m[3].length > 4 || !m[4] ? 1 : m[3].length);
    const inner = [m[4]];
    i++;
    while (i < n) {
      const l = lines[i];
      if (!l.trim()) { // a blank line continues the item only when what follows is indented under it
        let j = i;
        while (j < n && !lines[j].trim()) j++;
        if (j < n && indentOf(lines[j]) >= content) { for (; i < j; i++) inner.push(""); continue; }
        break;
      }
      const ind = indentOf(l);
      if (ind >= content) { inner.push(l.slice(content)); i++; continue; }
      if (BULLET.test(l) && ind > markerIndent) { inner.push(l.slice(ind)); i++; continue; } // a nested list, shorter indent
      if (BULLET.test(l) || startsBlock(l)) break;
      inner.push(l.trim()); // a lazy continuation of the paragraph
      i++;
    }
    let task = null;
    const t = /^\[([ xX])\][ \t]+/.exec(inner[0]);
    if (t) { task = t[1] !== " "; inner[0] = inner[0].slice(t[0].length); }
    items.push({ task, blocks: blocks(inner, refs) });
    // blank lines between two items of the same list
    let j = i;
    while (j < n && !lines[j].trim()) j++;
    if (j > i && j < n && BULLET.test(lines[j]) && indentOf(lines[j]) <= baseIndent + 1) {
      const b = BULLET.exec(lines[j]);
      if (/\d/.test(b[2]) === ordered && (ordered ? b[2].slice(-1) : b[2]) === mark) i = j;
    }
  }
  out.push({ type: "list", ordered, start: ordered ? parseInt(first[2], 10) : null, items });
  return i;
}

// splitRow: a table row's cells; \| and pipes inside `code` stay in the cell
function splitRow(line) {
  let s = line.trim();
  if (s.startsWith("|")) s = s.slice(1);
  if (s.endsWith("|") && !s.endsWith("\\|")) s = s.slice(0, -1);
  const cells = [];
  let cur = "", code = false;
  for (let k = 0; k < s.length; k++) {
    const c = s[k];
    if (c === "\\" && s[k + 1] === "|") { cur += code ? "\\|" : "|"; k++; continue; }
    if (c === "`") code = !code;
    if (c === "|" && !code) { cells.push(cur); cur = ""; continue; }
    cur += c;
  }
  cells.push(cur);
  return cells.map((c) => c.replace(/\\\|/g, "|"));
}

// htmlBlock: the images (<img src alt>) and the text without tags
function htmlBlock(src) {
  const images = [];
  for (const m of src.matchAll(/<img\b[^>]*>/gi)) {
    const attr = (name) => (new RegExp(`\\b${name}\\s*=\\s*(?:"([^"]*)"|'([^']*)'|([^\\s>]+))`, "i").exec(m[0]) || []).slice(1).find((v) => v != null);
    const s = attr("src");
    if (s) images.push({ src: s, alt: attr("alt") || "" });
  }
  const text = decodeEntities(src.replace(/<!--[\s\S]*?-->/g, "").replace(/<[^>]*>/g, " ")).replace(/\s+/g, " ").trim();
  return { type: "html", images, text };
}

function decodeEntities(s) {
  return s.replace(/&(amp|lt|gt|quot|#39|nbsp);/g, (_, e) => ({ amp: "&", lt: "<", gt: ">", quot: "\"", "#39": "'", nbsp: " " })[e]);
}

const PUNCT = /[!-/:-@[-`{-~]/;
const isSpace = (c) => c == null || /\s/.test(c);
const isWord = (c) => c != null && /[\p{L}\p{N}]/u.test(c);

// parseInline: one paragraph's text -> inline nodes
export function parseInline(src, refs = new Map()) {
  const out = [];
  let buf = "";
  const flush = () => { if (buf) { out.push({ t: "text", v: buf }); buf = ""; } };
  let i = 0;
  while (i < src.length) {
    const c = src[i];
    const rest = src.slice(i);

    if (c === "\\") {
      if (src[i + 1] === "\n") { flush(); out.push({ t: "br" }); i += 2; continue; }
      if (PUNCT.test(src[i + 1] || "")) { buf += src[i + 1]; i += 2; continue; }
    }

    if (c === "\n") {
      if (/ {2,}$/.test(buf)) { buf = buf.replace(/ +$/, ""); flush(); out.push({ t: "br" }); }
      else buf = buf.replace(/ +$/, "") + " ";
      i++;
      continue;
    }

    if (c === "`") {
      const run = /^`+/.exec(rest)[0];
      let end = src.indexOf(run, i + run.length);
      while (end > -1 && src[end + run.length] === "`") end = src.indexOf(run, end + run.length + 1);
      if (end > -1) {
        flush();
        let v = src.slice(i + run.length, end).replace(/\n/g, " ");
        if (v.length > 2 && v[0] === " " && v[v.length - 1] === " " && v.trim()) v = v.slice(1, -1);
        out.push({ t: "code", v });
        i = end + run.length;
        continue;
      }
      buf += run;
      i += run.length;
      continue;
    }

    if (c === "!" && src[i + 1] === "[") {
      const r = linkAt(src, i + 1, refs);
      if (r) { flush(); out.push({ t: "image", src: r.href, alt: plainText(parseInline(r.label, refs)) }); i = r.end; continue; }
    }

    if (c === "[") {
      const r = linkAt(src, i, refs);
      if (r) { flush(); out.push({ t: "link", href: r.href, c: parseInline(r.label, refs) }); i = r.end; continue; }
    }

    if (c === "<") {
      const a = /^<((?:https?|mailto):[^\s<>]+)>/i.exec(rest);
      if (a) { flush(); out.push({ t: "link", href: a[1], c: [{ t: "text", v: a[1] }] }); i += a[0].length; continue; }
      const tag = /^<(\/?)([a-zA-Z][\w-]*)\b[^>]*>/.exec(rest);
      if (tag) {
        const name = tag[2].toLowerCase();
        if (name === "br") { flush(); out.push({ t: "br" }); }
        else if (name === "img") { const h = htmlBlock(tag[0]); if (h.images[0]) { flush(); out.push({ t: "image", ...h.images[0] }); } }
        i += tag[0].length; // other tags: dropped, their text stays
        continue;
      }
      const cm = /^<!--[\s\S]*?-->/.exec(rest);
      if (cm) { i += cm[0].length; continue; }
    }

    if ((c === "h" || c === "H") && !isWord(src[i - 1])) {
      const u = /^https?:\/\/[^\s<]*[^\s<.,:;"')\]!?*_~]/i.exec(rest);
      if (u) {
        let url = u[0];
        // a closing ")" belongs to the url only when it opened one
        while (url.endsWith(")") && (url.match(/\(/g) || []).length < (url.match(/\)/g) || []).length) url = url.slice(0, -1);
        flush();
        out.push({ t: "link", href: url, c: [{ t: "text", v: url }] });
        i += url.length;
        continue;
      }
    }

    if (c === "&") {
      const e = /^&(amp|lt|gt|quot|#39|nbsp);/.exec(rest);
      if (e) { buf += decodeEntities(e[0]); i += e[0].length; continue; }
    }

    if (c === "*" || c === "_" || c === "~") {
      const run = /^(\*+|_+|~+)/.exec(rest)[0];
      const tries = c === "~" ? (run.length >= 2 ? [["~~", "del"]] : []) : run.length >= 2 ? [[c + c, "strong"]] : [[c, "em"]];
      let done = false;
      for (const [d, t] of tries) {
        if (c === "_" && isWord(src[i - 1])) break; // snake_case stays text
        const from = i + d.length;
        if (isSpace(src[from])) continue;
        const k = closeAt(src, from, d);
        if (k < 0) continue;
        flush();
        out.push({ t, c: parseInline(src.slice(from, k), refs) });
        i = k + d.length;
        done = true;
        break;
      }
      if (done) continue;
      // no closer: a ** run gives up one character (its rest may still open an em); others stay text
      const take = c !== "~" && run.length >= 2 ? 1 : run.length;
      buf += run.slice(0, take);
      i += take;
      continue;
    }

    buf += c;
    i++;
  }
  flush();
  return out;
}

// closeAt: where the delimiter d that opened at from closes (-1 = nowhere); skips `code` spans
function closeAt(src, from, d) {
  for (let k = from + 1; k <= src.length - d.length; k++) {
    if (src[k] === "`") {
      const run = /^`+/.exec(src.slice(k))[0];
      const end = src.indexOf(run, k + run.length);
      if (end > -1) { k = end + run.length - 1; continue; }
    }
    if (src[k] === "\\") { k++; continue; }
    if (src.slice(k, k + d.length) !== d || isSpace(src[k - 1])) continue;
    const ch = d[0];
    if (d.length === 1 && (src[k + 1] === ch || src[k - 1] === ch)) continue; // part of a ** run
    let end = k + d.length;
    if (d.length === 2) while (src[end] === ch) end++; // ***: the strong closes on the last two, the em inside gets the first
    if (ch === "_" && isWord(src[end])) continue;
    return end - d.length;
  }
  return -1;
}

// linkAt: [label](href "title") / [label][ref] / [label] at src[i] === "["; null when it is not a link
function linkAt(src, i, refs) {
  let depth = 0, j = i;
  for (; j < src.length; j++) {
    const c = src[j];
    if (c === "\\") { j++; continue; }
    if (c === "`") { const run = /^`+/.exec(src.slice(j))[0]; const e = src.indexOf(run, j + run.length); if (e > -1) { j = e + run.length - 1; continue; } }
    if (c === "[") depth++;
    else if (c === "]" && --depth === 0) break;
  }
  if (j >= src.length) return null;
  const label = src.slice(i + 1, j);
  if (src[j + 1] === "(") {
    let k = j + 2;
    while (src[k] === " ") k++;
    let href = "";
    if (src[k] === "<") {
      const e = src.indexOf(">", k);
      if (e < 0) return null;
      href = src.slice(k + 1, e);
      k = e + 1;
    } else {
      let par = 0;
      for (; k < src.length; k++) {
        const c = src[k];
        if (c === "\\" && PUNCT.test(src[k + 1] || "")) { href += src[++k]; continue; }
        if (/\s/.test(c)) break;
        if (c === "(") par++;
        else if (c === ")") { if (!par) break; par--; }
        href += c;
      }
    }
    while (src[k] === " ") k++;
    const title = /^("[^"]*"|'[^']*'|\([^)]*\))/.exec(src.slice(k));
    if (title) k += title[0].length;
    while (src[k] === " ") k++;
    if (src[k] !== ")") return null;
    return { label, href, end: k + 1 };
  }
  if (src[j + 1] === "[") {
    const e = src.indexOf("]", j + 2);
    if (e > -1) {
      const id = normRef(src.slice(j + 2, e) || label);
      if (refs.has(id)) return { label, href: refs.get(id), end: e + 1 };
    }
  }
  if (refs.has(normRef(label))) return { label, href: refs.get(normRef(label)), end: j + 1 };
  return null;
}

// plainText: the text of inline nodes (alt texts, heading ids)
export function plainText(nodes) {
  return nodes.map((n) => n.v != null ? n.v : n.c ? plainText(n.c) : n.alt || "").join("");
}

// slugify: a heading's id the way GitHub makes it (lowercase, no punctuation, spaces -> "-")
export function slugify(text) {
  return String(text).trim().toLowerCase().replace(/[^\p{L}\p{N}\s_-]/gu, "").replace(/\s/g, "-");
}

// resolveLink: what a link / image source in the file at filePath points to.
// { kind: "external", url } | { kind: "anchor", id } | { kind: "file", path, anchor } (relative to the folder) | null
export function resolveLink(href, filePath) {
  const h = String(href || "").trim();
  if (!h) return null;
  if (/^(https?:|mailto:)/i.test(h)) return { kind: "external", url: h };
  if (/^[a-z][\w+.-]*:/i.test(h) || h.startsWith("//")) return null; // javascript:, data:, file:, other schemes
  if (h.startsWith("#")) return { kind: "anchor", id: decode(h.slice(1)) };
  const hash = h.indexOf("#");
  const anchor = hash > -1 ? decode(h.slice(hash + 1)) : "";
  let p = (hash > -1 ? h.slice(0, hash) : h).replace(/\?.*$/, "");
  const parts = p.startsWith("/") ? [] : filePath.split("/").slice(0, -1);
  for (const seg of decode(p).split("/")) {
    if (!seg || seg === ".") continue;
    if (seg === "..") { if (!parts.length) return null; parts.pop(); continue; }
    parts.push(seg);
  }
  if (!parts.length) return null;
  return { kind: "file", path: parts.join("/"), anchor };
}

function decode(s) {
  try { return decodeURIComponent(s); } catch { return s; }
}
