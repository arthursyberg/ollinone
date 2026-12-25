import assert from "node:assert/strict";
import { test } from "node:test";

import { angleOf, pointOn, segmentPath } from "./ring.ts";

test("the first segment is centred at the top and the others go round clockwise", () => {
  assert.deepEqual(pointOn(100, 50, angleOf(0, 4)), { x: 100, y: 50 });
  assert.deepEqual(pointOn(100, 50, angleOf(1, 4)), { x: 150, y: 100 });
  assert.deepEqual(pointOn(100, 50, angleOf(2, 4)), { x: 100, y: 150 });
});

test("a segment over half the ring takes the long way round", () => {
  assert.match(segmentPath(100, 50, 0, 1, 10), /A50 50 0 1 1/);
  assert.match(segmentPath(100, 50, 0, 2, 10), /A50 50 0 0 1/);
});
