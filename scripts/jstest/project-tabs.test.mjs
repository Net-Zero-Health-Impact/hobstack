// Tests for closing the project tabs not opened for a while. Run: node --test scripts/jstest/*.test.mjs
import test from "node:test";
import assert from "node:assert/strict";
import { pruneTabs } from "../../internal/web/static/js/project-tabs-logic.js";

const H = 3600e3;

test("off (0): nothing closes, the current tab's time is refreshed", () => {
  const r = pruneTabs([1, 2], { 1: 0, 2: 0 }, { now: 100 * H, maxAgeMs: 0, current: 2 });
  assert.deepEqual(r.ids, [1, 2]);
  assert.equal(r.seen[2], 100 * H);
});

test("tabs not opened for longer than the limit close, in order; the current one never", () => {
  const seen = { 1: 0, 2: 99 * H, 3: 0, 4: 50 * H };
  const r = pruneTabs([1, 2, 3, 4], seen, { now: 100 * H, maxAgeMs: 24 * H, current: 3 });
  assert.deepEqual(r.ids, [2, 3]);
  assert.deepEqual(Object.keys(r.seen).sort(), ["2", "3"]);
  assert.equal(r.seen[3], 100 * H);
});

test("a tab with no time yet (opened before the setting) starts counting now", () => {
  const r = pruneTabs([1, 5], { 1: 99 * H }, { now: 100 * H, maxAgeMs: H, current: null });
  assert.deepEqual(r.ids, [1, 5]);
  assert.equal(r.seen[5], 100 * H);
});

test("exactly at the limit the tab stays", () => {
  const r = pruneTabs([1], { 1: 0 }, { now: H, maxAgeMs: H, current: null });
  assert.deepEqual(r.ids, [1]);
});
