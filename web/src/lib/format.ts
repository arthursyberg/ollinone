import type { AppNeeds } from "../api.ts";

/** byteSize says how much App Data takes, in the units a person reads: 1.2 GB. */
export function byteSize(bytes: number): string {
  const units = ["B", "kB", "MB", "GB", "TB"];
  let i = 0;
  while (bytes >= 1000 && i < units.length - 1) {
    bytes /= 1000;
    i++;
  }
  return `${i === 0 ? bytes : bytes.toFixed(1)} ${units[i]}`;
}

/** when is a moment from the Hub as the reader's device writes dates and times. */
export function when(iso: string): string {
  return new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
}

/** whenDay is the day of a moment from the Hub, as the reader's device writes it. */
export function whenDay(iso: string): string {
  return new Date(iso).toLocaleDateString(undefined, { dateStyle: "medium" });
}

/** needsList is what an App Package declares the App needs from the Core, one line each. */
export function needsList(n: AppNeeds): string[] {
  return [
    ...n.databases.map((d) => {
      const engine = d.engine === "redis" ? "Redis" : d.version ? `PostgreSQL ${d.version}` : "PostgreSQL";
      const extensions = d.extensions?.length ? ` with ${d.extensions.join(", ")}` : "";
      return `${engine} database “${d.name}”${d.isolated ? " on an instance of its own" : ""}${extensions}`;
    }),
    ...n.storage.map((s) => `File storage “${s}”`),
    ...n.secrets.map((s) => `Generated secret “${s}”`),
  ];
}

/** ago is how long before now a moment was, such as "9 hours ago"; from a week on, its day. */
export function ago(iso: string, now: number): string {
  const minutes = Math.floor((now - Date.parse(iso)) / 60_000);
  if (minutes < 1) return "just now";
  const count = (n: number, unit: string) => `${n} ${unit}${n === 1 ? "" : "s"} ago`;
  if (minutes < 60) return count(minutes, "minute");
  if (minutes < 24 * 60) return count(Math.floor(minutes / 60), "hour");
  if (minutes < 7 * 24 * 60) return count(Math.floor(minutes / (24 * 60)), "day");
  return whenDay(iso);
}
