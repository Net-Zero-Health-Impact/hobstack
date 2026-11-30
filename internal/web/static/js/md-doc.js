// md-doc.js: draws a Markdown document (md-doc-logic.js parseDoc) as DOM, with el() only: the file's text stays text,
// raw HTML in it never becomes HTML. Used by the code explorer's Preview on .md files.
import { el } from "./ui.js";
import { highlightInto, languageFor } from "./highlight.js";
import { codeBlock } from "./md.js";
import { parseDoc, plainText, resolveLink, slugify } from "./md-doc-logic.js";

// renderDoc(text, opts) -> <article class="mdoc">
// opts.filePath: the file's path in its folder (relative links and images resolve against it)
// opts.imageUrl(path): the URL of a file of the folder (an image), or null when it is not in the project
// opts.hasFile(path): whether the folder's list has that file
// opts.openFile(path, anchor): open another file of the folder
export function renderDoc(text, opts) {
  const root = el("article", { class: "mdoc" });
  const ids = new Map(); // slug -> times used, for unique heading anchors (like GitHub: x, x-1, x-2)
  const ctx = { ...opts, root, ids };
  root.append(...parseDoc(text).blocks.map((b) => block(b, ctx)));
  return root;
}

// scrollToAnchor: the heading whose anchor is id, scrolled into view; false when there is none
export function scrollToAnchor(root, id) {
  const want = slugify(id);
  const h = [...root.querySelectorAll("[data-anchor]")].find((n) => n.dataset.anchor === id || n.dataset.anchor === want);
  if (!h) return false;
  h.scrollIntoView({ block: "start" });
  return true;
}

function block(b, ctx) {
  switch (b.type) {
    case "heading": {
      const slug = slugify(plainText(b.inline)) || "section";
      const n = ctx.ids.get(slug) || 0;
      ctx.ids.set(slug, n + 1);
      return el("h" + b.level, { "data-anchor": n ? `${slug}-${n}` : slug }, inlines(b.inline, ctx));
    }
    case "para": return el("p", {}, inlines(b.inline, ctx));
    case "code": {
      const code = el("code", {});
      highlightInto(code, b.text, b.lang ? (languageFor("x." + b.lang) || b.lang) : null);
      return codeBlock(el("pre", { class: "md-pre" }, code), b.text);
    }
    case "quote": return el("blockquote", {}, b.blocks.map((x) => block(x, ctx)));
    case "hr": return el("hr");
    case "list": {
      const items = b.items.map((it) => el("li", { class: it.task != null ? "mdoc-task" : null },
        it.task != null ? el("input", { type: "checkbox", checked: it.task, disabled: true, "aria-label": it.task ? "Done" : "Not done" }) : null,
        it.blocks.map((x) => block(x, ctx))));
      return el(b.ordered ? "ol" : "ul", { start: b.ordered && b.start !== 1 ? b.start : null }, items);
    }
    case "table": {
      const cell = (tag, inl, i) => el(tag, { style: b.align[i] ? `text-align:${b.align[i]}` : null }, inlines(inl, ctx));
      return el("div", { class: "mdoc-table" }, el("table", {},
        el("thead", {}, el("tr", {}, b.head.map((c, i) => cell("th", c, i)))),
        el("tbody", {}, b.rows.map((r) => el("tr", {}, r.map((c, i) => cell("td", c, i)))))));
    }
    case "frontmatter": return el("pre", { class: "md-pre mdoc-front" }, el("code", {}, b.text));
    case "html": return el("div", { class: "mdoc-html" }, b.images.map((im) => image(im.src, im.alt, ctx)), b.text ? el("p", {}, b.text) : null);
    default: return null;
  }
}

function inlines(nodes, ctx) {
  return nodes.map((n) => {
    switch (n.t) {
      case "text": return n.v;
      case "br": return el("br");
      case "code": return el("code", {}, n.v);
      case "strong": return el("strong", {}, inlines(n.c, ctx));
      case "em": return el("em", {}, inlines(n.c, ctx));
      case "del": return el("del", {}, inlines(n.c, ctx));
      case "image": return image(n.src, n.alt, ctx);
      case "link": return link(n, ctx);
      default: return null;
    }
  });
}

function image(src, alt, ctx) {
  const r = resolveLink(src, ctx.filePath);
  const url = !r ? null : r.kind === "external" ? (/^https?:/i.test(r.url) ? r.url : null) : r.kind === "file" ? ctx.imageUrl(r.path) : null;
  if (!url) return el("span", { class: "mdoc-noimg", title: src }, alt || src);
  const img = el("img", { src: url, alt, loading: "lazy" });
  img.addEventListener("error", () => img.replaceWith(el("span", { class: "mdoc-noimg", title: src }, alt || src)), { once: true });
  return img;
}

function link(n, ctx) {
  const kids = inlines(n.c, ctx);
  const r = resolveLink(n.href, ctx.filePath);
  if (!r) return el("span", { class: "mdoc-deadlink", title: n.href }, kids);
  if (r.kind === "external") return el("a", { href: r.url, target: "_blank", rel: "noopener noreferrer", title: r.url }, kids);
  if (r.kind === "anchor") {
    return el("a", { href: "#", title: "#" + r.id, onclick: (e) => { e.preventDefault(); scrollToAnchor(ctx.root, r.id); } }, kids);
  }
  if (r.path === ctx.filePath) { // a link to a heading of this same file
    return el("a", { href: "#", title: r.anchor ? "#" + r.anchor : r.path, onclick: (e) => { e.preventDefault(); if (r.anchor) scrollToAnchor(ctx.root, r.anchor); } }, kids);
  }
  if (!ctx.hasFile(r.path)) return el("span", { class: "mdoc-deadlink", title: `${r.path} is not in the project's file list` }, kids);
  return el("a", { href: "#", title: r.path + (r.anchor ? "#" + r.anchor : ""),
    onclick: (e) => { e.preventDefault(); ctx.openFile(r.path, r.anchor); } }, kids);
}
