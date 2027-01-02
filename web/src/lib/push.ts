// Registering this browser for pushes of Critical Alerts.

/** Whether Critical Alerts are pushed to this browser. */
export type PushState = "unsupported" | "blocked" | "off" | "on";

/** Hub is what the Hub's API offers for pushes. */
export interface Hub {
  push: () => Promise<{ publicKey: string; registered: boolean }>;
  registerPush: (subscription: PushSubscriptionJSON) => Promise<void>;
  unregisterPush: () => Promise<void>;
}

interface Subscription {
  /** The Hub's public key it was made with. */
  key: string;
  json: PushSubscriptionJSON;
  unsubscribe: () => Promise<void>;
}

/** Browser is what the browser offers for pushes (see push-browser.ts). */
export interface Browser {
  supported: boolean;
  permission: () => NotificationPermission;
  askPermission: () => Promise<NotificationPermission>;
  current: () => Promise<Subscription | null>;
  subscribe: (publicKey: string) => Promise<Subscription>;
}

/**
 * syncPush brings the Hub in line with this browser, without asking the
 * Admin anything: a browser they turned pushes on in registers again after
 * a new sign-in or a Hub Restore, which ended its registration.
 */
export async function syncPush(browser: Browser, hub: Hub): Promise<PushState> {
  if (!browser.supported) return "unsupported";
  const [{ publicKey, registered }, subscription] = await Promise.all([hub.push(), browser.current()]);
  const permission = browser.permission();
  if (!subscription || permission !== "granted") {
    if (registered) await hub.unregisterPush();
    return permission === "denied" ? "blocked" : "off";
  }
  if (subscription.key === publicKey) {
    await hub.registerPush(subscription.json);
    return "on";
  }
  await subscription.unsubscribe();
  await hub.registerPush((await browser.subscribe(publicKey)).json);
  return "on";
}

/** turnPushOn asks for permission and registers. Call it from a click. */
export async function turnPushOn(browser: Browser, hub: Hub): Promise<PushState> {
  const permission = await browser.askPermission();
  if (permission !== "granted") return permission === "denied" ? "blocked" : "off";
  await (await browser.current())?.unsubscribe();
  const subscription = await browser.subscribe((await hub.push()).publicKey);
  try {
    await hub.registerPush(subscription.json);
  } catch (err) {
    await subscription.unsubscribe();
    throw err;
  }
  return "on";
}

export async function turnPushOff(browser: Browser, hub: Hub): Promise<PushState> {
  await hub.unregisterPush();
  await (await browser.current())?.unsubscribe();
  return "off";
}
