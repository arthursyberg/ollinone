// What "Connect phone" and Home make of a User's connected phones. No imports but
// types, so `node --test` runs it as it is.
import type { Device, InstalledApp } from "../api";

/** newPhone is the phone connected last of those whose ids are not in known, if any. */
export function newPhone(known: ReadonlySet<number>, now: Device[]): Device | undefined {
  return now.filter((d) => !known.has(d.id)).sort((a, b) => b.id - a.id)[0];
}

/** withoutPhone is the Apps with a phone app that none of the User's phones is connected to. */
export function withoutPhone<A extends Pick<InstalledApp, "id" | "pairing">>(apps: A[], phones: Device[]): A[] {
  return apps.filter((a) => a.pairing && !phones.some((d) => d.appId === a.id));
}
