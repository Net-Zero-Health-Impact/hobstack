// Tests for the pure logic of the shared search / ask field. Run: node --test scripts/jstest/
import test from "node:test";
import assert from "node:assert/strict";
import { fold, taskMatcher, omniRows, enterAction } from "../../internal/web/static/js/omnibox-logic.js";

test("fold lowercases and drops diacritics", () => {
  assert.equal(fold("Șterge Ăla"), "sterge ala");
});

test("taskMatcher uses the board's rule", () => {
  assert.equal(taskMatcher("t-215")({ title: "x", number: 215 }), true);
  assert.equal(taskMatcher("215")({ title: "x", number: 215 }), true);
  assert.equal(taskMatcher("sterge")({ title: "Șterge cache", number: 1 }), true);
  assert.equal(taskMatcher("zzz")({ title: "a", number: 1 }), false);
  assert.equal(taskMatcher("")({ title: "a", number: 1 }), true);
});

const projects = Array.from({ length: 10 }, (_, i) => ({ id: i + 1, name: `Project ${i + 1}`, category: "" }));

test("an empty field lists the recent projects, at most 8, the current one not first", () => {
  const rows = omniRows({ q: "", tasks: [], projects, recent: [3, 1], currentId: 1, root: { id: 7, name: "Atlas" } });
  assert.equal(rows.length, 8);
  assert.ok(rows.every((r) => r.kind === "project"));
  assert.equal(rows[0].project.id, 3);
  assert.notEqual(rows[1].project.id, 1);
});

test("tasks: open ones first, then done by most recent, max 6, never archived", () => {
  const tasks = [
    { id: 1, number: 1, title: "login old", status: "done", updatedAt: "2026-11-01T10:00:00Z" },
    { id: 2, number: 2, title: "login archived", status: "archived", updatedAt: "2026-11-25T10:00:00Z" },
    { id: 3, number: 3, title: "login new", status: "done", updatedAt: "2026-11-20T10:00:00Z" },
    ...[4, 5, 6, 7, 8].map((n) => ({ id: n, number: n, title: `login ${n}`, status: "queued", updatedAt: "2026-11-02T10:00:00Z" })),
  ];
  const rows = omniRows({ q: "login", tasks, projects, recent: [], currentId: 1, root: null });
  const ids = rows.filter((r) => r.kind === "task").map((r) => r.task.id);
  assert.deepEqual(ids, [4, 5, 6, 7, 8, 3]);
});

test("projects match by name after the tasks, max 5", () => {
  const rows = omniRows({ q: "project", tasks: [], projects, recent: [], currentId: null, root: null });
  assert.equal(rows.length, 5);
  assert.ok(rows.every((r) => r.kind === "project"));
});

test("no match: a send row with a root, otherwise none", () => {
  const root = { id: 7, name: "Atlas" };
  assert.deepEqual(omniRows({ q: " refactor auth ", tasks: [], projects, recent: [], currentId: 1, root }),
    [{ kind: "send", text: "refactor auth", root }]);
  assert.deepEqual(omniRows({ q: "refactor auth", tasks: [], projects, recent: [], currentId: 1, root: null }),
    [{ kind: "none" }]);
});

test("enterAction", () => {
  const send = [{ kind: "send", text: "refactor auth", root: { id: 7, name: "Atlas" } }];
  assert.deepEqual(enterAction(send, 0), { type: "send", text: "refactor auth", agentId: 7 });
  const rows = [{ kind: "task", task: { id: 5 } }, { kind: "project", project: { id: 9 } }];
  assert.deepEqual(enterAction(rows, 1, { newTab: true }), { type: "project", id: 9, newTab: true });
  assert.deepEqual(enterAction(rows, 99), { type: "task", id: 5 });
  assert.equal(enterAction([{ kind: "none" }], 0), null);
  assert.equal(enterAction([], 0), null);
});
