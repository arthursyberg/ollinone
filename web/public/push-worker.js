// The Hub's service worker. It only shows pushes of Critical Alerts: it
// caches nothing and answers no request.

const alerts = "/settings/alerts";

self.addEventListener("push", (event) => {
  let message = {};
  try {
    message = event.data.json();
  } catch {
    // Shown without details: a browser ends pushes that show nothing.
  }
  event.waitUntil(
    self.registration.showNotification(message.title || "Your Hub needs you", {
      body: message.body || "There is a Critical Alert.",
      // A repeat takes the place of the page before it, and sounds again.
      tag: message.tag || "alert",
      renotify: true,
      requireInteraction: true,
      icon: "/favicon.svg",
    }),
  );
});

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  event.waitUntil(
    (async () => {
      const windows = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
      const open = windows.find((w) => w.url.startsWith(self.location.origin + "/"));
      if (!open) return self.clients.openWindow(alerts);
      await open.focus();
      try {
        await open.navigate(alerts);
      } catch {
        // A page from before this worker cannot be navigated by it.
        await self.clients.openWindow(alerts);
      }
    })(),
  );
});

// The browser replaced its subscription by itself. If the Hub cannot be
// told now, the Admin's next visit does it.
self.addEventListener("pushsubscriptionchange", (event) => {
  event.waitUntil(
    (async () => {
      const options = event.oldSubscription?.options;
      const subscription = event.newSubscription ?? (options && (await self.registration.pushManager.subscribe(options)));
      if (!subscription) return;
      await fetch("/api/v1/push", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(subscription.toJSON()),
      });
    })(),
  );
});
