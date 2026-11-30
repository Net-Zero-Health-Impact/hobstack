import { test } from "node:test";
import assert from "node:assert/strict";
import { parseDoc, parseInline, resolveLink, slugify } from "../../internal/web/static/js/md-doc-logic.js";

const types = (blocks) => blocks.map((b) => b.type);

test("headings: ATX levels, closing hashes, setext", () => {
  const { blocks } = parseDoc("# One\n## Two ##\n###### Six\n\nTitle\n=====\n\nSub\n---\n");
  assert.deepEqual(blocks.map((b) => [b.type, b.level, b.inline[0].v]),
    [["heading", 1, "One"], ["heading", 2, "Two"], ["heading", 6, "Six"], ["heading", 1, "Title"], ["heading", 2, "Sub"]]);
});

test("paragraph lines join with a space; two trailing spaces make a break", () => {
  const { blocks } = parseDoc("a\nb  \nc");
  assert.deepEqual(blocks[0].inline, [{ t: "text", v: "a b" }, { t: "br" }, { t: "text", v: "c" }]);
});

test("fenced and indented code keep their text", () => {
  const { blocks } = parseDoc("```go\nfunc x() {}\n\n  y\n```\n\n~~~\nz\n~~~\n\n    indented\n    code\n\ntext");
  assert.deepEqual(blocks.slice(0, 3), [
    { type: "code", lang: "go", text: "func x() {}\n\n  y" },
    { type: "code", lang: "", text: "z" },
    { type: "code", lang: "", text: "indented\ncode" },
  ]);
  assert.equal(blocks[3].type, "para");
});

test("an unclosed fence runs to the end", () => {
  assert.deepEqual(parseDoc("```\na\nb").blocks, [{ type: "code", lang: "", text: "a\nb" }]);
});

test("hr, quote with nested blocks and lazy lines", () => {
  const { blocks } = parseDoc("---\n\n> # Q\n> one\ntwo\n\n***");
  assert.deepEqual(types(blocks), ["hr", "quote", "hr"]);
  assert.deepEqual(types(blocks[1].blocks), ["heading", "para"]);
  assert.equal(blocks[1].blocks[1].inline[0].v, "one two");
});

test("lists: bullets, ordered start, nesting, tasks, loose items", () => {
  const { blocks } = parseDoc("- a\n  - b\n  - c\n- [x] done\n- [ ] todo\n\n3. three\n4. four\n\n   more of four");
  assert.deepEqual(types(blocks), ["list", "list"]);
  const ul = blocks[0];
  assert.equal(ul.ordered, false);
  assert.equal(ul.items.length, 3);
  assert.deepEqual(types(ul.items[0].blocks), ["para", "list"]);
  assert.equal(ul.items[0].blocks[1].items.length, 2);
  assert.deepEqual(ul.items.map((it) => it.task), [null, true, false]);
  assert.equal(ul.items[1].blocks[0].inline[0].v, "done");
  const ol = blocks[1];
  assert.equal(ol.ordered, true);
  assert.equal(ol.start, 3);
  assert.deepEqual(types(ol.items[1].blocks), ["para", "para"]);
});

test("a nested list under an ordered item with a shorter indent stays nested", () => {
  const { blocks } = parseDoc("1. a\n  - b\n2. c");
  assert.equal(blocks.length, 1);
  assert.equal(blocks[0].items.length, 2);
  assert.deepEqual(types(blocks[0].items[0].blocks), ["para", "list"]);
});

test("tables: header, alignment, cells with escaped pipes and code", () => {
  const { blocks } = parseDoc("| Name | Value |\n|:-----|------:|\n| a \\| b | `x|y` |\n| c |");
  const t = blocks[0];
  assert.equal(t.type, "table");
  assert.deepEqual(t.align, ["left", "right"]);
  assert.equal(t.head[0][0].v, "Name");
  assert.equal(t.rows[0][0][0].v, "a | b");
  assert.deepEqual(t.rows[0][1], [{ t: "code", v: "x|y" }]);
  assert.equal(t.rows[1].length, 2, "short rows are padded");
});

test("front matter, html comments and html blocks", () => {
  const { blocks } = parseDoc("---\ntitle: x\n---\n<!-- hidden\nstill -->\n<p align=\"center\">\n  <img src=\"logo.png\" alt=\"Logo\">\n  Hello <b>there</b>\n</p>\n\ntext");
  assert.deepEqual(blocks.slice(0, 2), [
    { type: "frontmatter", text: "title: x" },
    { type: "html", images: [{ src: "logo.png", alt: "Logo" }], text: "Hello there" },
  ]);
  assert.equal(blocks[2].type, "para");
});

test("reference definitions are removed and used by links", () => {
  const { blocks } = parseDoc("See [the docs][d] and [Home].\n\n[d]: https://x.dev/docs \"T\"\n[home]: <./README.md>");
  assert.equal(blocks.length, 1);
  const links = blocks[0].inline.filter((n) => n.t === "link");
  assert.deepEqual(links.map((l) => l.href), ["https://x.dev/docs", "./README.md"]);
});

test("inline: code, strong, em, del, nesting, escapes", () => {
  assert.deepEqual(parseInline("**a *b* c** _d_ ~~e~~ `f*g*` \\*h\\*"), [
    { t: "strong", c: [{ t: "text", v: "a " }, { t: "em", c: [{ t: "text", v: "b" }] }, { t: "text", v: " c" }] },
    { t: "text", v: " " }, { t: "em", c: [{ t: "text", v: "d" }] },
    { t: "text", v: " " }, { t: "del", c: [{ t: "text", v: "e" }] },
    { t: "text", v: " " }, { t: "code", v: "f*g*" },
    { t: "text", v: " *h*" },
  ]);
});

test("inline: underscores inside words and lone stars stay text", () => {
  assert.deepEqual(parseInline("snake_case_name and 2 * 3 * 4"), [{ t: "text", v: "snake_case_name and 2 * 3 * 4" }]);
});

test("inline: links, images, autolinks, bare urls, html tags", () => {
  const n = parseInline("[x **y**](a.md#s \"t\") ![pic](img/p.png) <https://a.b> see https://c.d/e. x<br>y <kbd>K</kbd>");
  assert.deepEqual(n[0], { t: "link", href: "a.md#s", c: [{ t: "text", v: "x " }, { t: "strong", c: [{ t: "text", v: "y" }] }] });
  assert.deepEqual(n[2], { t: "image", src: "img/p.png", alt: "pic" });
  assert.deepEqual(n[4], { t: "link", href: "https://a.b", c: [{ t: "text", v: "https://a.b" }] });
  assert.deepEqual(n[6], { t: "link", href: "https://c.d/e", c: [{ t: "text", v: "https://c.d/e" }] });
  assert.deepEqual(n.slice(7), [{ t: "text", v: ". x" }, { t: "br" }, { t: "text", v: "y K" }]);
});

test("inline: a link with parentheses in the url and an unmatched bracket", () => {
  assert.deepEqual(parseInline("[w](https://en.wikipedia.org/wiki/Go_(lang)) [no"), [
    { t: "link", href: "https://en.wikipedia.org/wiki/Go_(lang)", c: [{ t: "text", v: "w" }] },
    { t: "text", v: " [no" },
  ]);
});

test("slugify like GitHub", () => {
  assert.equal(slugify("Hello, World!"), "hello-world");
  assert.equal(slugify("Done (onboarding) — v1.3"), "done-onboarding--v13");
  assert.equal(slugify("  Ünicode é  "), "ünicode-é");
});

test("resolveLink: external, anchors, relative and root paths", () => {
  assert.deepEqual(resolveLink("https://x.dev/a", "docs/a.md"), { kind: "external", url: "https://x.dev/a" });
  assert.deepEqual(resolveLink("mailto:a@b.c", "a.md"), { kind: "external", url: "mailto:a@b.c" });
  assert.deepEqual(resolveLink("#setup", "a.md"), { kind: "anchor", id: "setup" });
  assert.deepEqual(resolveLink("../README.md#top", "docs/guide/a.md"), { kind: "file", path: "docs/README.md", anchor: "top" });
  assert.deepEqual(resolveLink("./img/my%20pic.png?raw=1", "docs/a.md"), { kind: "file", path: "docs/img/my pic.png", anchor: "" });
  assert.deepEqual(resolveLink("/cmd/main.go", "docs/a.md"), { kind: "file", path: "cmd/main.go", anchor: "" });
  assert.equal(resolveLink("../../x.md", "docs/a.md"), null, "above the folder");
  assert.equal(resolveLink("javascript:alert(1)", "a.md"), null);
  assert.equal(resolveLink("", "a.md"), null);
});

test("inline: triple stars and unclosed runs", () => {
  assert.deepEqual(parseInline("***both*** and **bold**text"), [
    { t: "strong", c: [{ t: "em", c: [{ t: "text", v: "both" }] }] },
    { t: "text", v: " and " }, { t: "strong", c: [{ t: "text", v: "bold" }] }, { t: "text", v: "text" },
  ]);
  assert.deepEqual(parseInline("a * b ** c"), [{ t: "text", v: "a * b ** c" }]);
  assert.equal(parseInline("**open")[0].v, "**open");
});

test("an indented reference definition is code, not a definition", () => {
  assert.deepEqual(parseDoc("    [ref]: x\n\n[ref]").blocks.map((b) => b.type), ["code", "para"]);
});
