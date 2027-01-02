// Run with `npm test` (node --test): registering this browser for pushes of
// Critical Alerts, and what its service worker shows.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import vm from "node:vm";

import { type Browser, type Hub, syncPush, turnPushOff, turnPushOn } from "./push.ts";

/** home is a Hub and a browser that remember what was asked of them. */
function home(start: { permission?: NotificationPermission; answer?: NotificationPermission; subscribedWith?: string; registered?: boolean; refuse?: boolean } = {}) {
  const key = "BAAA";
  const state = { permission: start.permission ?? "default", registered: start.registered ?? false, subscribedWith: start.subscribedWith, sent: [] as unknown[] };
  const subscription = (by: string) => ({
    key: by,
    json: { endpoint: `https://fcm.googleapis.com/${by}` },
    unsubscribe: async () => void (state.subscribedWith = undefined),
  });
  const browser: Browser = {
    supported: true,
    permission: () => state.permission,
    askPermission: async () => (state.permission = start.answer ?? "granted"),
    current: async () => (state.subscribedWith ? subscription(state.subscribedWith) : null),
    subscribe: async (by) => subscription((state.subscribedWith = by)),
  };
  const hub: Hub = {
    push: async () => ({ publicKey: key, registered: state.registered }),
    registerPush: async (s) => {
      if (start.refuse) throw new Error("unknown push service");
      state.sent.push(s);
      state.registered = true;
    },
    unregisterPush: async () => void (state.registered = false),
  };
  return { browser, hub, state, key };
}

test("opening the Hub asks for nothing and registers nothing by itself", async () => {
  const { browser, hub, state } = home();
  assert.equal(await syncPush(browser, hub), "off");
  assert.equal(state.permission, "default");
  assert.deepEqual(state.sent, []);
  const old = { ...browser, supported: false };
  assert.equal(await syncPush(old, hub), "unsupported");
});

test("turning pushes on and off", async () => {
  const { browser, hub, state, key } = home();
  assert.equal(await turnPushOn(browser, hub), "on");
  assert.deepEqual(state.sent, [{ endpoint: `https://fcm.googleapis.com/${key}` }]);
  assert.equal(await turnPushOff(browser, hub), "off");
  assert.equal(state.registered, false);
  assert.equal(state.subscribedWith, undefined);
  assert.equal(await syncPush(browser, hub), "off", "it stays off");
});

test("a browser that refuses permission is not registered", async () => {
  const { browser, hub, state } = home({ answer: "denied" });
  assert.equal(await turnPushOn(browser, hub), "blocked");
  assert.deepEqual(state.sent, []);
});

test("a browser the Hub refuses keeps no subscription", async () => {
  const { browser, hub, state } = home({ refuse: true });
  await assert.rejects(turnPushOn(browser, hub), /unknown push service/);
  assert.equal(state.subscribedWith, undefined);
});

test("after a new sign-in or a Hub Restore the browser registers again", async () => {
  const { browser, hub, state } = home({ permission: "granted", subscribedWith: "BAAA" });
  assert.equal(await syncPush(browser, hub), "on");
  assert.equal(state.registered, true);
});

test("a Hub with a new key gets a new subscription", async () => {
  const { browser, hub, state, key } = home({ permission: "granted", subscribedWith: "BOLD" });
  assert.equal(await syncPush(browser, hub), "on");
  assert.equal(state.subscribedWith, key);
});

test("the Hub forgets a browser that dropped its subscription or permission", async () => {
  const lost = home({ permission: "granted", registered: true });
  assert.equal(await syncPush(lost.browser, lost.hub), "off");
  assert.equal(lost.state.registered, false);
  const blocked = home({ permission: "denied", registered: true });
  assert.equal(await syncPush(blocked.browser, blocked.hub), "blocked");
  assert.equal(blocked.state.registered, false);
});

/** worker runs the service worker and returns how to send it an event. */
function worker(windows: { url: string; focus: () => void; navigate: (to: string) => Promise<void> }[] = []) {
  const handlers: Record<string, (e: object) => void> = {};
  const shown: { title: string; options: NotificationOptions }[] = [];
  const opened: string[] = [];
  const fetched: { url: string; init: RequestInit }[] = [];
  const self = {
    addEventListener: (type: string, f: (e: object) => void) => (handlers[type] = f),
    location: { origin: "https://hub.example.com" },
    registration: {
      showNotification: async (title: string, options: NotificationOptions) => void shown.push({ title, options }),
      pushManager: { subscribe: async () => ({ toJSON: () => ({ endpoint: "https://fcm.googleapis.com/new" }) }) },
    },
    clients: { matchAll: async () => windows, openWindow: async (url: string) => void opened.push(url) },
  };
  vm.runInNewContext(readFileSync(new URL("../../public/push-worker.js", import.meta.url), "utf8"), {
    self,
    fetch: async (url: string, init: RequestInit) => (fetched.push({ url, init }), { ok: true }),
  });
  const send = async (type: string, event: object) => {
    let done: Promise<unknown> = Promise.resolve();
    handlers[type]({ ...event, waitUntil: (p: Promise<unknown>) => (done = p) });
    await done;
  };
  return { send, shown, opened, fetched };
}

test("a push shows one notification that stays, and a repeat sounds again", async () => {
  const w = worker();
  await w.send("push", { data: { json: () => ({ title: "Your Hub needs you", body: "The Tunnel is down.", tag: "alert-3" }) } });
  assert.equal(w.shown[0].title, "Your Hub needs you");
  const o = w.shown[0].options as NotificationOptions & { renotify: boolean };
  assert.deepEqual([o.body, o.tag, o.renotify, o.requireInteraction], ["The Tunnel is down.", "alert-3", true, true]);
  // Browsers stop pushes to a worker that shows nothing.
  await w.send("push", { data: null });
  assert.equal(w.shown.length, 2);
});

test("a notification opens the Alerts, in the Hub's tab if there is one", async () => {
  let closed = 0;
  const notification = { close: () => closed++ };
  const none = worker();
  await none.send("notificationclick", { notification });
  assert.deepEqual(none.opened, ["/settings/alerts"]);
  const went: string[] = [];
  const open = worker([{ url: "https://hub.example.com/", focus: () => went.push("focus"), navigate: async (to) => void went.push(to) }]);
  await open.send("notificationclick", { notification });
  assert.deepEqual(went, ["focus", "/settings/alerts"]);
  assert.deepEqual(open.opened, []);
  assert.equal(closed, 2);
});

test("a subscription the browser renews reaches the Hub", async () => {
  const w = worker();
  await w.send("pushsubscriptionchange", { oldSubscription: { options: {} } });
  assert.equal(w.fetched[0].url, "/api/v1/push");
  assert.equal(w.fetched[0].init.method, "PUT");
  assert.deepEqual(JSON.parse(w.fetched[0].init.body as string), { endpoint: "https://fcm.googleapis.com/new" });
});
