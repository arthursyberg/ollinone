// Run with `npm test` (node --test): what the Updates screen says while the
// Core checks for a Release and once it is done.
import assert from "node:assert/strict";
import { test } from "node:test";

import type { Update, Updates } from "../api.ts";
import { NOT_HEARD_AFTER, progressText, releaseCheck } from "./release-check.ts";

const asked = "2026-12-24T12:00:00.5Z";
const earlier = "2026-12-24T02:10:00Z";
const later = "2026-12-24T12:03:00.123456789Z";

function updates(over: Partial<Updates>): Updates {
  return { release: "1.0.0", checkedAt: earlier, history: [], canCheckNow: true, run: null, finishedAt: earlier, ...over };
}

function update(outcome: Update["outcome"], finishedAt: string): Update {
  return { from: "1.0.0", to: "1.1.0", startedAt: finishedAt, finishedAt, outcome };
}

test("nothing is said when no check is followed", () => {
  assert.deepEqual(releaseCheck(updates({}), null, 0), { state: "idle" });
});

test("a check just asked for is under way until the Core reports, but not for ever", () => {
  assert.deepEqual(releaseCheck(updates({}), asked, 1000), { state: "under-way", step: "asked", release: "" });
  assert.deepEqual(releaseCheck(updates({ finishedAt: null }), asked, 1000).state, "under-way");
  const silent = releaseCheck(updates({}), asked, NOT_HEARD_AFTER);
  assert.ok(silent.state === "over" && !silent.ok && /has not said/.test(silent.text));
});

test("a nightly run shows without having been asked for", () => {
  const run = { startedAt: asked, step: "downloading" as const, release: "1.1.0" };
  assert.deepEqual(releaseCheck(updates({ run }), null, 0), { state: "under-way", step: "downloading", release: "1.1.0" });
});

test("an installed Release is named", () => {
  const u = updates({ release: "1.1.0", finishedAt: later, history: [update("updated", later)] });
  assert.deepEqual(releaseCheck(u, asked, 1000), { state: "over", ok: true, updated: true, text: "OllinOne 1.1.0 is installed." });
});

test("a rolled-back Release is a failure, even when the check also has an error", () => {
  for (const outcome of ["rolled-back", "rollback-failed"] as const) {
    const u = updates({ finishedAt: later, checkError: "x", history: [update(outcome, later)] });
    const c = releaseCheck(u, asked, 1000);
    assert.ok(c.state === "over" && !c.ok && !c.updated && /1\.1\.0 did not start/.test(c.text));
  }
});

test("nothing newer means up to date", () => {
  const u = updates({ finishedAt: later, history: [update("updated", earlier)] });
  const c = releaseCheck(u, asked, 1000);
  assert.ok(c.state === "over" && c.ok && !c.updated && /up to date/.test(c.text));
});

test("a Release rolled back earlier is not called up to date", () => {
  const u = updates({ finishedAt: later, history: [update("rolled-back", earlier)] });
  const c = releaseCheck(u, asked, 1000);
  assert.ok(c.state === "over" && c.ok && /1\.1\.0 failed here before/.test(c.text));
});

test("a check that failed says so", () => {
  const c = releaseCheck(updates({ finishedAt: later, checkError: "no such host" }), asked, 1000);
  assert.ok(c.state === "over" && !c.ok);
});

test("a Hub that stops answering mid-update is restarting", () => {
  assert.match(progressText({ state: "under-way", step: "downloading", release: "1.1.0" }, true), /restarting/);
  assert.match(progressText({ state: "under-way", step: "checking", release: "" }, true), /not answering/);
});
