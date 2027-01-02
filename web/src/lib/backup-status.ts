// How the last backup to a Backup Destination, and the last Test Restore
// from it, went: what the Backups screen shows of each at a glance. No
// imports but types, so `node --test` runs it as it is.
import type { Destination, TestRestoreResult } from "../api";

/** BackupGlance is how the last backup to a Backup Destination went. */
export type BackupGlance =
  | { state: "never" }
  | { state: "ok"; at: string }
  | { state: "paused"; at: string; lastSuccessAt: string | null }
  | { state: "failed"; at: string; error: string; lastSuccessAt: string | null };

/**
 * backupGlance says whether the last backup failed: it did when an error
 * was recorded after the last success (or with no success at all). One
 * that waits for the internet is paused, whatever the last one did.
 */
export function backupGlance(
  d: Pick<Destination, "lastSuccessAt" | "lastFailureAt" | "lastError"> & Partial<Pick<Destination, "pausedSince">>,
): BackupGlance {
  if (d.pausedSince) return { state: "paused", at: d.pausedSince, lastSuccessAt: d.lastSuccessAt };
  const failedAfter =
    d.lastError !== "" &&
    d.lastFailureAt !== null &&
    (d.lastSuccessAt === null || Date.parse(d.lastFailureAt) > Date.parse(d.lastSuccessAt));
  if (failedAfter) return { state: "failed", at: d.lastFailureAt!, error: d.lastError, lastSuccessAt: d.lastSuccessAt };
  if (d.lastSuccessAt) return { state: "ok", at: d.lastSuccessAt };
  return { state: "never" };
}

/**
 * TestRestoreGlance is how the last Test Restore from a Backup Destination
 * went. skipped tells of one put off since: it is never a pass, and never
 * hides an earlier failure.
 */
export type TestRestoreGlance =
  | { state: "never" }
  | { state: "ok"; at: string; app: string }
  | { state: "skipped"; at: string; reason: string; lastPassedAt: string | null }
  | { state: "failed"; at: string; error: string; skipped?: string };

/** testRestoreGlance says whether the last Test Restore passed, and what it brought back. */
export function testRestoreGlance(
  d: Pick<Destination, "lastTestAt" | "lastTestApp" | "lastTestError"> &
    Partial<Pick<Destination, "lastTestSkippedAt" | "lastTestSkipped">>,
): TestRestoreGlance {
  if (d.lastTestAt && d.lastTestError)
    return { state: "failed", at: d.lastTestAt, error: d.lastTestError, ...(d.lastTestSkipped && { skipped: d.lastTestSkipped }) };
  if (d.lastTestSkippedAt)
    return { state: "skipped", at: d.lastTestSkippedAt, reason: d.lastTestSkipped ?? "", lastPassedAt: d.lastTestAt };
  if (!d.lastTestAt) return { state: "never" };
  return { state: "ok", at: d.lastTestAt, app: d.lastTestApp };
}

/**
 * testRestoreSummary is what to tell the Admin after a Test Restore they
 * asked for, naming each destination it failed for, or did not test, by
 * describe(name).
 */
export function testRestoreSummary(
  results: TestRestoreResult[],
  describe: (destination: string) => string,
): { ok: boolean; text: string } {
  const names = (rs: TestRestoreResult[]) => rs.map((r) => describe(r.destination)).join(" and ");
  if (results.length === 0) return { ok: true, text: "There is no backup to test yet." };
  const paused = results.filter((r) => r.paused);
  const skipped = results.filter((r) => r.skipped);
  const failed = results.filter((r) => !r.ok && !r.paused && !r.skipped);
  const passed = results.filter((r) => r.ok);
  const text: string[] = [];
  if (failed.length > 0) text.push(`The test restore failed for ${names(failed)}.`);
  else if (passed.length === results.length) text.push("Every destination test-restored intact.");
  else if (passed.length > 0) text.push(`${skipped.length > 0 ? "Every other destination" : "Every destination within reach"} test-restored intact.`);
  for (const r of skipped) text.push(`The Hub did not test ${describe(r.destination)}: ${r.skipped}.`);
  if (paused.length > 0) text.push(`Without internet, the Hub could not test ${names(paused)}.`);
  return { ok: failed.length === 0 && skipped.length === 0, text: text.join(" ") };
}
