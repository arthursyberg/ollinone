// Run with `npm test` (node --test): which screen of first-run setup a
// browser sees.
import assert from "node:assert/strict";
import { test } from "node:test";

import type { SetupStatus } from "../api.ts";
import { setupScreen } from "./setup-screen.ts";

const atCore: SetupStatus = {
  step: "tunnel",
  open: true,
  door: "core",
  homeNetwork: true,
  claimed: false,
  connected: false,
};
const atHub: SetupStatus = { ...atCore, step: "admin", door: "local", homeNetwork: true, claimed: true, connected: true };
const done: SetupStatus = { ...atHub, step: "done", open: false };

test("only local HTTPS offers setup and restore", () => {
  assert.equal(setupScreen(atCore, false), "trust");
  assert.equal(setupScreen({ ...atCore, step: "admin", claimed: true }, false), "trust");
  assert.equal(setupScreen({ ...atCore, homeNetwork: false }, false), "not-home");
  assert.equal(setupScreen({ ...atHub, door: "tunnel" }, false), "not-home");
  assert.equal(setupScreen({ ...atHub, homeNetwork: false }, false), "not-home");
  assert.equal(setupScreen({ ...atHub, step: "tunnel" }, false), "token");
  assert.equal(setupScreen({ ...atHub, step: "domain" }, false), "domain");
  assert.equal(setupScreen({ ...atHub, step: "verify" }, false), "routes");
  assert.equal(setupScreen(atHub, false), "admin");
  assert.equal(setupScreen({ ...atHub, claimed: false, local: true }, false), "token");
});

test("a Hub Restore shows whatever step setup is at, until it ends", () => {
  const restore = { state: "restoring", backupTakenAt: "2026-12-01T02:00:00Z", updatedAt: "2026-12-09T10:00:00Z" } as const;
  assert.equal(setupScreen({ ...atHub, claimed: false, restore }, false), "restoring");
  assert.equal(setupScreen({ ...done, restore }, false), "restoring");
  assert.equal(setupScreen({ ...atHub, restore: { ...restore, state: "failed", error: "disk full" } }, false), "admin");
  assert.equal(setupScreen({ ...done, restore: { ...restore, state: "restored" } }, false), "sign-in");
});

test("a Hub already set up offers only the SSH step, to the Admin who just finished", () => {
  assert.equal(setupScreen({ ...done, sshKeyStep: true }, true), "ssh");
  assert.equal(setupScreen({ ...done, sshKeyStep: true }, false), "sign-in");
  assert.equal(setupScreen({ ...done, sshKeyStep: false }, true), "home");
});
