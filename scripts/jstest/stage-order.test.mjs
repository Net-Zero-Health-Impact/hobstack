import { test } from "node:test";
import assert from "node:assert/strict";
import { moveStage } from "../../internal/web/static/js/stage-order.js";

const list = () => [{ id: 1, name: "a" }, { id: 2, name: "b" }, { id: 3, name: "c" }];
const ids = (l) => l.map((s) => s.id);

test("moves a stage to the target's place", () => {
  assert.deepEqual(ids(moveStage(list(), 1, 3)), [2, 3, 1]);
  assert.deepEqual(ids(moveStage(list(), 3, 1)), [3, 1, 2]);
  assert.deepEqual(ids(moveStage(list(), 1, 2)), [2, 1, 3]);
});

test("no move: same stage or unknown id", () => {
  assert.equal(moveStage(list(), 2, 2), null);
  assert.equal(moveStage(list(), 9, 1), null);
  assert.equal(moveStage(list(), 1, 9), null);
});

test("does not mutate the input", () => {
  const l = list();
  moveStage(l, 1, 3);
  assert.deepEqual(ids(l), [1, 2, 3]);
});
