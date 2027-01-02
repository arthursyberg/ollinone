import assert from "node:assert/strict";
import { test } from "node:test";

import { olderKitText, unsynchronized } from "./older-kits.ts";

test("the Kit a drive still needs is told by its date and how its key starts", () => {
  const text = olderKitText([{ keyStart: "7K2QD", savedAt: "2026-03-14T12:00:00Z" }]);
  assert.match(text, /2026/);
  assert.match(text, /starts with 7K2QD$/);
  assert.equal(olderKitText([{ keyStart: "7K2QD", savedAt: null }]), "the Recovery Kit whose backup encryption key starts with 7K2QD");
  assert.match(olderKitText([{ keyStart: "AAAAA", savedAt: null }, { keyStart: "BBBBB", savedAt: null }]), /AAAAA, or the Recovery Kit .*BBBBB$/);
});

test("only destinations with an older Kit are unsynchronized", () => {
  const hubDisk = { name: "hub-disk", olderKits: undefined };
  const drive = { name: "external", olderKits: [{ keyStart: "7K2QD", savedAt: null }] };
  assert.deepEqual(unsynchronized([hubDisk, drive, { name: "bucket", olderKits: [] }]), [drive]);
});
