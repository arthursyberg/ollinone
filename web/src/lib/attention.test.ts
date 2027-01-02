import assert from "node:assert/strict";
import { test } from "node:test";

import type { Alert, AppStatus } from "../api";
import { appTone, problemOf, problemsNow } from "./attention.ts";

const at = "2026-12-24T10:00:00Z";
const alert = (kind: string, subject: string): Alert => ({ kind, subject, message: "m", raisedAt: at, updatedAt: at });
const status = (id: string, state: AppStatus["state"], health: AppStatus["health"]) =>
  ({ id, name: id, state, health }) as AppStatus;

test("an App's tone", () => {
  assert.equal(appTone(undefined), "unknown");
  assert.equal(appTone(status("a", "running", "healthy")), "ok");
  assert.equal(appTone(status("a", "running", "unknown")), "ok");
  assert.equal(appTone(status("a", "running", "unhealthy")), "bad");
  assert.equal(appTone(status("a", "restarting", "unknown")), "bad");
  assert.equal(appTone(status("a", "stopped", "unknown")), "off");
  assert.equal(appTone(status("a", "updating", "unknown")), "off");
});

test("Alerts the Hub can do something about say what", () => {
  assert.deepEqual(problemOf(alert("app_unhealthy", "x.notes")).fix, { do: "restart", appId: "x.notes" });
  assert.deepEqual(problemOf(alert("backup_overdue", "bucket")).fix, { do: "back-up" });
  assert.equal(problemOf(alert("tunnel_down", "tunnel")).fix, undefined);
  const rolledBack = problemOf(alert("app_update_rolled_back", "x.notes"));
  assert.equal(rolledBack.fix, undefined);
  assert.equal(rolledBack.look.to, "/settings/apps/x.notes");
  assert.equal(problemOf(alert("a_newer_kind", "x")).look.to, "/settings");
});

test("a failing App shows once, before and after its Alert; a stopped one is no problem", () => {
  const failing = status("x.notes", "running", "unhealthy");
  assert.equal(problemsNow([], [failing, status("b", "stopped", "unknown")]).length, 1);
  assert.equal(problemsNow([alert("app_unhealthy", "x.notes")], [failing]).length, 1);
});
