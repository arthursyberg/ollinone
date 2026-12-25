// Where a check for a new Release, and the update after it, stands: what the
// Updates screen says while the Core works and once it is done. No imports
// but types, so `node --test` runs it as it is.
import type { UpdateRun, Updates } from "../api";

/** NOT_HEARD_AFTER is how long, in ms, the Core may take to say it started. */
export const NOT_HEARD_AFTER = 2 * 60 * 1000;

export type ReleaseCheck =
  | { state: "idle" }
  | { state: "under-way"; step: "asked" | UpdateRun["step"]; release: string }
  | { state: "over"; ok: boolean; text: string; updated: boolean };

/**
 * releaseCheck says where the check followed since a moment (when it was
 * asked for, or when a nightly one started; the Hub's clock) stands. since
 * is null when none is followed; waited is how long ago, in ms, it was
 * asked for.
 */
export function releaseCheck(u: Updates, since: string | null, waited: number): ReleaseCheck {
  if (u.run) return { state: "under-way", step: u.run.step, release: u.run.release ?? "" };
  if (since === null) return { state: "idle" };
  const from = Date.parse(since);
  if (u.finishedAt === null || Date.parse(u.finishedAt) < from) {
    if (waited < NOT_HEARD_AFTER) return { state: "under-way", step: "asked", release: "" };
    return over(false, "The Core took the request but has not said how it went. It still checks by itself every night.");
  }

  const newest = u.history[0];
  if (newest && Date.parse(newest.finishedAt) >= from) {
    switch (newest.outcome) {
      case "updated":
        return { ...over(true, `OllinOne ${newest.to} is installed.`), updated: true };
      case "rolled-back":
        return over(false, `OllinOne ${newest.to} did not start properly, so the Core went back to the Release before it.`);
      default:
        return over(false, `OllinOne ${newest.to} did not start properly, and going back failed too. Restarting the Core tries again.`);
    }
  }
  if (u.checkError) return over(false, "The check did not succeed. Nothing was changed.");
  if (newest && newest.outcome !== "updated") {
    return over(true, `There is nothing new to install. OllinOne ${newest.to} failed here before, so the Core waits for a newer one.`);
  }
  return over(true, "This Hub is up to date.");
}

function over(ok: boolean, text: string) {
  return { state: "over" as const, ok, text, updated: false };
}

/** progressText says what the Core is doing; away is whether the Hub stopped answering. */
export function progressText(check: Extract<ReleaseCheck, { state: "under-way" }>, away: boolean): string {
  const release = check.release ? `OllinOne ${check.release}` : "the new Release";
  switch (check.step) {
    case "asked":
    case "checking":
      return away ? "The Hub is not answering. Trying again…" : "Checking for a new Release…";
    case "downloading":
      // The Hub may go away before this screen hears that installing began.
      return away ? `Installing ${release}. The Hub is restarting…` : `Downloading ${release}…`;
    case "installing":
      return `Installing ${release}. The Hub is away for a few minutes while it restarts; this screen carries on by itself.`;
    case "rolling-back":
      return `${release} did not start properly. Going back to the Release before it…`;
  }
}
