// Run with `npm test` (node --test): what a household reads on the Recovery
// Kit when the person who ran the Hub is not there to help.
import assert from "node:assert/strict";
import { test } from "node:test";

import { recoveryKitText } from "./recovery-kit.ts";

const code = "7K2QD-00000-11111-22222-33333-44444";
const whole = {
  adminUsername: "operator",
  hubUrls: ["https://hub.example.com", "https://hub.home.arpa"],
  recoveryCode: code,
  backupKey: "AAAAA-BBBBB",
};
const here = "https://here.example";
const day = new Date("2026-12-24T12:00:00Z");

test("the page says where to go, what to type and who the Admin is", () => {
  const text = recoveryKitText(whole, here, day);
  for (const want of ["https://hub.example.com/recover", "https://hub.home.arpa/recover", code, "operator", "AAAAA-BBBBB", "2026-12-24"])
    assert.ok(text.includes(want), `missing ${want} in:\n${text}`);
  assert.ok(!text.includes(here));
});

test("a disk key and its instructions appear only when the Kit has one", () => {
  assert.doesNotMatch(recoveryKitText(whole, here, day), /disk/i);
  const text = recoveryKitText({ ...whole, diskRecoveryKey: "fhhrkbnc-ttrdjnul" }, here, day);
  assert.match(text, /fhhrkbnc-ttrdjnul/);
  assert.match(text, /asks for a disk key/);
});

test("a Kit that names no address uses the one it was made at", () => {
  assert.match(recoveryKitText({ recoveryCode: code }, here, day), /https:\/\/here\.example\/recover/);
});

test("a page with only the backup key keeps the earlier code and does not explain using one", () => {
  const text = recoveryKitText({ backupKey: "AAAAA-BBBBB" }, here, day);
  assert.match(text, /earlier Recovery Kit/);
  assert.doesNotMatch(text, /\/recover/);
  assert.match(text, /new machine/);
});
