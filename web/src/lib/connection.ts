// What to tell a User about the connections the Hub depends on. No imports,
// so `node --test` runs it as it is.

/** Connection is whether the Hub reaches the internet, as it says itself. */
export interface Connection {
  online: boolean;
  since: string;
}

/** ConnectionNotice is one thing about the connection worth a line on every screen. */
export interface ConnectionNotice {
  title: string;
  text: string;
}

/** connectionNotice is what to tell about the connection, or null when all is well or not yet known. */
export function connectionNotice(hub: Connection | null, admin: boolean): ConnectionNotice | null {
  if (!hub || hub.online !== false) return null;
  return {
    title: "The Hub has no internet connection.",
    text:
      "Apps still work at home. Until it is back, nobody can reach the Hub from away" +
      (admin ? ", and the Shop and backups to a bucket wait. They catch up by themselves." : "."),
  };
}
