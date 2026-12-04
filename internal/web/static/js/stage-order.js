// The order of a project's own columns (stages) after dragging one header onto another (pure logic, tested in
// scripts/jstest/stage-order.test.mjs).

// moveStage: a new list with stage fromId at the place of stage toId, the others in their order;
// null when there is nothing to move (the same stage or an unknown id).
export function moveStage(stages, fromId, toId) {
  const from = stages.findIndex((s) => s.id === fromId);
  const to = stages.findIndex((s) => s.id === toId);
  if (from < 0 || to < 0 || from === to) return null;
  const out = stages.slice();
  const [moved] = out.splice(from, 1);
  out.splice(to, 0, moved);
  return out;
}
