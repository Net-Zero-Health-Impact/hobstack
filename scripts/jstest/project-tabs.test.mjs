// Tests for closing the project tabs not opened for a while. Run: node --test scripts/jstest/*.test.mjs
import test from "node:test";
import assert from "node:assert/strict";
import { pruneTabs, weekdayMs } from "../../internal/web/static/js/project-tabs-logic.js";

const H = 3600e3;
const B = new Date(2026, 0, 5).getTime(); // Monday 5 January 2026, local midnight: the base of the times below

test("off (0): nothing closes, the current tab's time is refreshed", () => {
  const r = pruneTabs([1, 2], { 1: B, 2: 0 }, { now: B + 100 * H, maxAgeMs: 0, current: 2 });
  assert.deepEqual(r.ids, [1, 2]);
  assert.equal(r.seen[2], B + 100 * H);
});

test("tabs not opened for longer than the limit close, in order; the current one never", () => {
  const seen = { 1: B, 2: B + 99 * H, 3: B, 4: B + 50 * H };
  const r = pruneTabs([1, 2, 3, 4], seen, { now: B + 100 * H, maxAgeMs: 24 * H, current: 3 });
  assert.deepEqual(r.ids, [2, 3]);
  assert.deepEqual(Object.keys(r.seen).sort(), ["2", "3"]);
  assert.equal(r.seen[3], B + 100 * H);
});

test("a tab with no time yet (opened before the setting) starts counting now", () => {
  const r = pruneTabs([1, 5], { 1: B + 99 * H }, { now: B + 100 * H, maxAgeMs: H, current: null });
  assert.deepEqual(r.ids, [1, 5]);
  assert.equal(r.seen[5], B + 100 * H);
});

test("exactly at the limit the tab stays", () => {
  const r = pruneTabs([1], { 1: B }, { now: B + H, maxAgeMs: H, current: null });
  assert.deepEqual(r.ids, [1]);
});

test("the weekend does not count: a tab left on Friday evening is still there on Monday morning", () => {
  const fri = B + 4 * 24 * H + 20 * H; // Friday 20:00
  const mon = B + 7 * 24 * H + 9 * H; // next Monday 09:00
  const r = pruneTabs([1], { 1: fri }, { now: mon, maxAgeMs: 24 * H, current: null });
  assert.deepEqual(r.ids, [1]);
  assert.equal(weekdayMs(fri, mon), 13 * H);
});

test("weekday time still closes tabs: Friday evening to Tuesday morning is over 12 hours", () => {
  const fri = B + 4 * 24 * H + 20 * H;
  const tue = B + 8 * 24 * H + 9 * H;
  const r = pruneTabs([1], { 1: fri }, { now: tue, maxAgeMs: 12 * H, current: null });
  assert.deepEqual(r.ids, []);
});

test("weekdayMs: a time entirely in the weekend counts zero", () => {
  const sat = B + 5 * 24 * H + 10 * H;
  assert.equal(weekdayMs(sat, sat + 30 * H), 0);
});
