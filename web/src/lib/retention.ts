// How long a Backup Destination keeps an App's backups, and what a backup
// leaves out, in words. No imports but types, so `node --test` runs it as it
// is.
import type { Omission, RetainedItem, RetentionLevel } from "../api";

/** levelNames says how far back each retention goes. */
export const levelNames: Record<RetentionLevel, string> = {
  critical: "12 months",
  standard: "4 weeks",
  exclude: "Left out",
};

/** retentionText names an App's databases and storage areas by how long their backups are kept. */
export function retentionText(items: RetainedItem[]): string {
  if (items.length === 0) return `${levelNames.critical}: its secrets.`;
  return (["critical", "standard", "exclude"] as const)
    .map((level) => ({ level, names: items.filter((i) => i.level === level).map((i) => i.name) }))
    .filter((g) => g.names.length > 0)
    .map((g) => `${levelNames[g.level]}: ${g.names.join(", ")}.`)
    .join(" ");
}

function join(parts: string[]): string {
  return parts.length < 2 ? parts.join("") : `${parts.slice(0, -1).join(", ")} and ${parts[parts.length - 1]}`;
}

/**
 * omittedText says what a backup does not hold, before restoring from it:
 * of one App, or, given what Apps are called, of a whole Hub.
 */
export function omittedText(omitted: Omission[], appName?: (app: string) => string): string {
  const parts = omitted.map((o) => {
    const what = appName ? `${o.name ?? "all data"} of ${appName(o.app)}` : (o.name ?? "any of its data");
    return `${what} (${o.reason === "excluded" ? "left out of backups" : "no longer kept"})`;
  });
  return `This backup does not hold ${join(parts)}. ${
    appName ? "The restored Hub will be without it." : "What the App has of it now stays as it is."
  }`;
}
