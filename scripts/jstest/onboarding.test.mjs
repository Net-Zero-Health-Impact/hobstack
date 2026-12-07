import { test } from "node:test";
import assert from "node:assert/strict";
import { pageKey, parseSeen, withSeen } from "../../internal/web/static/js/onboarding-logic.js";

test("pageKey maps routes to tip keys", () => {
  const cases = {
    "": "projects", "#/": "projects", "#/new": "new",
    "#/setup": "setup", "#/setup/abc1": "setup", "#/setup/folder/1/2": "setup",
    "#/p/3/edit": "project-edit", "#/p/3/edit?tab=team": "project-edit", "#/p/3/agents/new": "new-agent",
    "#/p/3": "tasks", "#/p/3/tasks/12": "tasks", "#/p/3/team/7": "team", "#/p/3/files": "files",
    "#/p/3/memory/5": "memory", "#/p/3/map/x": "map", "#/p/3/brainstorm/2": "brainstorm", "#/p/3/stats": "stats",
    "#/p/3/bogus": "tasks",
    "#/library/tools": "library", "#/library/skills": "library", "#/library/mcp": "library",
    "#/library/item/4": "library-item", "#/settings": "settings", "#/settings/updates": "settings",
    "#/library/mcp/add": null, "#/library/skill/add?project=1": null, "#/nowhere": null,
  };
  for (const [hash, key] of Object.entries(cases)) assert.equal(pageKey(hash), key, hash);
});

test("parseSeen tolerates bad values", () => {
  assert.deepEqual(parseSeen(null), []);
  assert.deepEqual(parseSeen("x"), []);
  assert.deepEqual(parseSeen("{}"), []);
  assert.deepEqual(parseSeen('["a",1]'), ["a"]);
});

test("withSeen adds a key once", () => {
  assert.deepEqual(withSeen(["a"], "a"), ["a"]);
  assert.deepEqual(withSeen(["a"], "b"), ["a", "b"]);
});
