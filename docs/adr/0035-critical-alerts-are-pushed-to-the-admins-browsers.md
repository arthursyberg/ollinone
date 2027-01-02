# Critical Alerts are pushed to the Admin's browsers

A Critical Alert has a banner, but only a Hub that is open shows it. The Hub now also sends it by Web Push to every browser the Admin turned pushes on in (`internal/push`).

* **What pages.** A Critical Alert pages as soon as it is raised or a Warning becomes one, and again every 6 hours until it is acknowledged or clears. Info and Warnings never page, and no setting makes them. An Alert that clears and comes back is a new one.
* **Alerts do not depend on it.** What is due is worked out from the open Alerts, and nothing in the Alerts tables refers to pushes. Each push is sent on its own, so a slow push service holds up no other. Its next try is put off before it is sent, so a Hub that stops halfway does not page in a loop.
* **Which browsers.** A registration belongs to one Hub session of the Admin and ends with it, by signing out or expiry (30 days at most). One the push service answers 404 or 410 for is removed. A browser that still has its subscription registers again when the Admin next opens the Hub signed in.
* **The key.** Browsers subscribe with the Hub's public VAPID key. The private half is in the Hub's database, sealed like its other secrets, so a Hub Restore brings it back. The registrations in the backup are dropped: some may have signed out since. If the key does not open, the Hub makes another and drops the registrations made with the old one.
* **Where pushes go.** The endpoint is an address the browser supplies. The Hub takes only HTTPS addresses at the push services of Chrome, Edge, Firefox and Safari. When it connects, it also checks the address the name resolved to, and refuses the home network, the platform's networks and the machine itself. It follows no redirect and uses no proxy.
* **What they say.** One fixed sentence for each kind of Alert, without the App, User or place, because it shows on a locked screen. The VAPID contact is OllinOne's repository, not the household.
* **Without internet.** Pushes wait for the end of an Internet Outage (ADR 0028). Alerts that cleared or were acknowledged meanwhile are not sent.

The encryption (RFC 8291) is about 50 lines on Go's own `crypto/hkdf`, `crypto/ecdh` and AES-GCM, checked against the RFC's example. The token is signed with go-jose, which the Hub already uses. There is no new dependency.

Considered and rejected:

* **`webpush-go`.** It would save those lines, but the sending, retries and address checks would still be the Hub's own.
* **Any push service on the internet.** An address check alone cannot tell a home's own public IPv6 addresses apart. The cost is that a browser with a push service of its own cannot register until the Hub learns its name.
* **Registrations that outlive the session.** A browser nobody is signed in on would go on showing what is wrong with the Hub.
