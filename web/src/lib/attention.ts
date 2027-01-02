// What needs an Admin, from the Hub's Alerts and the state of each App, and
// what can be done about it. No imports but types, so `node --test` runs it.
import type { Alert, AppStatus } from "../api";

/** Tone is how an App is doing, as the ring shows it; "unknown" until the Hub has said. */
export type Tone = "ok" | "bad" | "off" | "unknown";

/** appTone is the Tone of an App in this state. */
export function appTone(st: Pick<AppStatus, "state" | "health"> | undefined): Tone {
  if (!st) return "unknown";
  // Held for an update: the Hub raises an Alert if that does not finish.
  if (st.state === "stopped" || st.state === "updating") return "off";
  return st.state === "running" && st.health !== "unhealthy" ? "ok" : "bad";
}

/** Fix is what the Hub can do itself about a problem. */
export type Fix = { do: "restart"; appId: string } | { do: "back-up" } | { do: "test-restore" };

/** Problem is one thing that needs an Admin: what is wrong, a fix if the Hub has one, and where to look into it. */
export interface Problem {
  alert?: Alert;
  key: string;
  message: string;
  /** since is when it was first seen; absent for one the Hub has not raised as an Alert yet. */
  since?: string;
  fix?: Fix;
  look: { to: string; label: string };
}

const app = (id: string) => `/settings/apps/${encodeURIComponent(id)}`;
const backups = { to: "/settings/backups", label: "See Backups" };
const updates = { to: "/settings/updates", label: "See Updates" };

/** problemOf turns an Alert (its kinds are in internal/alerts) into a Problem. */
export function problemOf(a: Alert): Problem {
  const base = { alert: a, key: `${a.kind}/${a.subject}`, message: a.message, since: a.raisedAt };
  switch (a.kind) {
    case "app_unhealthy":
      return { ...base, fix: { do: "restart", appId: a.subject }, look: { to: app(a.subject), label: "Look into it" } };
    case "app_update_rolled_back":
    case "app_rollback_failed":
      return { ...base, look: { to: app(a.subject), label: "Look into it" } };
    case "backup_failed":
    case "backup_overdue":
    case "backup_key_pending":
      return { ...base, fix: { do: "back-up" }, look: backups };
    case "test_restore_failed":
    case "test_restore_skipped":
      return { ...base, fix: { do: "test-restore" }, look: backups };
    case "restore_failed":
      return { ...base, look: backups };
    case "update_rolled_back":
    case "update_rollback_failed":
      return { ...base, look: updates };
    case "disk_nearly_full":
      return { ...base, look: { to: "/settings/apps", label: "See what Apps store" } };
    case "tunnel_down":
      return { ...base, look: { to: "/settings/tunnel", label: "See the Tunnel" } };
    default:
      return { ...base, look: { to: "/settings", label: "See System" } };
  }
}

/**
 * problemsNow is everything that needs an Admin: the Alerts, and the Apps
 * failing right now that the Hub, which waits a while to be sure, has not
 * raised one for yet.
 */
export function problemsNow(alerts: Alert[], statuses: AppStatus[]): Problem[] {
  const raised = new Set(alerts.filter((a) => a.kind === "app_unhealthy").map((a) => a.subject));
  return [
    ...alerts.filter((a) => !a.snoozedUntil).map(problemOf),
    ...statuses
      .filter((st) => appTone(st) === "bad" && !raised.has(st.id))
      .map((st): Problem => ({
        key: `now/${st.id}`,
        message: st.state === "running" ? `${st.name} is not answering its health check.` : `${st.name} is not running.`,
        fix: { do: "restart", appId: st.id },
        look: { to: app(st.id), label: "Look into it" },
      })),
  ];
}
