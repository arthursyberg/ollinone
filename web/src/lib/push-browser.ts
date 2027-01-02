import { fromBase64url, toBase64url } from "@/lib/passkey";
import type { Browser } from "@/lib/push";

const worker = "/push-worker.js";

/** thisBrowser is the browser the Hub is open in. */
export const thisBrowser: Browser = {
  supported: window.isSecureContext && "serviceWorker" in navigator && "PushManager" in window && "Notification" in window,
  permission: () => Notification.permission,
  askPermission: () => Notification.requestPermission(),
  current: async () => {
    const registration = await navigator.serviceWorker.getRegistration("/");
    const subscription = await registration?.pushManager.getSubscription();
    return subscription ? wrap(subscription) : null;
  },
  subscribe: async (publicKey) => {
    await navigator.serviceWorker.register(worker);
    const { pushManager } = await navigator.serviceWorker.ready;
    return wrap(
      await pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: fromBase64url(publicKey) }).catch((err) => {
        throw new Error("This browser could not reach its push service. Check its connection and try again.", { cause: err });
      }),
    );
  },
};

function wrap(s: PushSubscription) {
  return {
    key: s.options.applicationServerKey ? toBase64url(s.options.applicationServerKey) : "",
    json: s.toJSON(),
    unsubscribe: async () => void (await s.unsubscribe()),
  };
}
