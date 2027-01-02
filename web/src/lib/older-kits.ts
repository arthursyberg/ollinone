// Which Recovery Kit a Backup Destination still needs while it is not
// synchronized with the newest one. No imports but types, so `node --test`
// runs it.
import type { Destination, OlderKit } from "../api";

/** olderKitText names the Recovery Kits one of which still opens a Backup Destination. */
export function olderKitText(kits: OlderKit[]): string {
  return kits
    .map((k) => {
      const key = `whose backup encryption key starts with ${k.keyStart}`;
      if (!k.savedAt) return `the Recovery Kit ${key}`;
      const day = new Date(k.savedAt).toLocaleDateString(undefined, { dateStyle: "long" });
      return `the Recovery Kit saved on ${day}, ${key}`;
    })
    .join(", or ");
}

/** unsynchronized lists the Backup Destinations that still need an older Recovery Kit. */
export function unsynchronized<D extends Pick<Destination, "olderKits">>(destinations: D[]): (D & { olderKits: OlderKit[] })[] {
  return destinations.flatMap((d) => (d.olderKits?.length ? [{ ...d, olderKits: d.olderKits }] : []));
}
