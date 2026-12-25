import assert from "node:assert/strict";
import { test } from "node:test";

import { matching } from "./palette.ts";

const commands = [
  { id: "1", label: "Restart Notes" },
  { id: "2", label: "Notes", detail: "Open App" },
  { id: "3", label: "Backups", words: "restore" },
];
const ids = (typed: string) => matching(commands, typed).map((c) => c.id);

test("nothing typed is everything", () => assert.deepEqual(ids(" "), ["1", "2", "3"]));
test("a label that starts with it comes first", () => assert.deepEqual(ids("not"), ["2", "1"]));
test("every word must match, in any order", () => {
  assert.deepEqual(ids("notes rest"), ["1"]);
  assert.deepEqual(ids("rest"), ["1", "3"]);
  assert.deepEqual(ids("otes"), []);
});
