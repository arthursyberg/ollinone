# OllinOne

OllinOne is a self-hosted hub for an all-in-one app suite. It holds no apps of its own: it installs, secures and stores data for the apps a household chooses. People use the **Hub** and every **App** in a browser, on any screen: a phone, a tablet, a monitor, or a TV with a computer plugged into it.

## Platform

**Core**:
The OllinOne operating system, installed from a thumbstick onto a machine that then runs only OllinOne. Hosts the **Hub** and decides what an **App** may use.
_Avoid_: OS, base image, host

**Scoped Host Mode**:
Running OllinOne on a Debian Stable or Ubuntu LTS machine that already has other services and its own administrator. OllinOne then manages only its own systemd units, folder and Docker objects. SSH, the firewall, disk encryption and everything else stay as they are, so there is no **Repair Key**. Otherwise the machine runs only OllinOne: appliance mode.
_Avoid_: Shared mode, host install, agent mode

**Hub**:
The web app a **Core** serves, where **Users** sign in and an **Admin** manages **Apps**. One **Hub** serves one household or small team.
_Avoid_: Dashboard, server, instance, tenant

**Release**:
A numbered version of everything a **Core** runs besides Debian: the **Hub** and the services it needs, published and signed by OllinOne. A **Core** moves to a newer **Release** by itself, at night or when an **Admin** asks for it, and goes back to the previous one if the new one fails to start.
_Avoid_: Version bundle, platform version, Core version

**Alert**:
A problem with a **Hub** that an **Admin** should know about, such as an **App** that keeps failing its health check, a nearly full disk or a failed backup. A Warning can be snoozed for an hour. A Critical Alert keeps a banner until the problem clears. An acknowledgement stops repeats while leaving the cause visible. A change of severity needs a new acknowledgement. Only a Critical Alert is also pushed to the browsers the **Admin** turned pushes on in. The **Hub** records recoveries as Info in the Alert history.
_Avoid_: Notification, warning, incident

**Home Network**:
The addresses a household's own devices use at home. First-run setup starts only from the **Home Network**, **Ingress Repair** is only offered on it, and the **Repair Key** only works from it. A connection that comes through the **Tunnel** is never from the **Home Network**, whatever address it shows.
_Avoid_: LAN, local network, intranet

**Repair Key**:
The one SSH key that may log in to a **Core** as its superuser, from the **Home Network** only, to repair the machine by hand. An **Admin** may set it during first-run setup or later in the **Hub**'s settings, and may remove it. Without one, nobody can log in over SSH, and no password ever can.
_Avoid_: SSH key, authorized key, root key, admin key

**Tunnel**:
An optional Cloudflare connection at the **Admin**'s domain. Cloudflare can see traffic on this route. The **Admin** can choose **Local access**, a **Tunnel** or both during setup, and can later change a configured **Tunnel**'s token or domain.

**Local access**:
HTTPS on the **Home Network**. With a canonical domain, the **Hub** and **Apps** use the same names at home and through any **Tunnel**. Without a domain, devices trust the **Core**'s certificate authority after verifying its root and use local names.

**Internet Outage**:
A time when the **Hub** cannot reach the internet at all. Sign-in, **Apps** and backups at home go on; the **Shop**, the **Tunnel** and backups to a bucket pause, and catch up by themselves. It raises no **Alert**: the **Hub** shows every **User** a notice instead.
_Avoid_: Offline mode, WAN loss

**Ingress**:
A way devices reach a **Hub** and its **Apps**: **Local access** or the **Tunnel**. A remote **Ingress** works away from home too.
_Avoid_: Entry point, connection, route

**Ingress Repair**:
Getting back into a **Hub** once every remote **Ingress** is down, from a page over local HTTPS that appears only then, only on the **Home Network**, and only for the recovery code from the **Recovery Kit**. It offers **Tunnel Repair**, or turns on **Local access**.
_Avoid_: Recovery mode, fallback access

**Tunnel Repair**:
The **Ingress Repair** that gives a **Hub** a new tunnel token.
_Avoid_: Recovery mode, reconnect, fallback access

## People

**User**:
A person with an account on a **Hub**. Signs in once at the **Hub** to reach every **App** they may use.
_Avoid_: Account, member

**Admin**:
The one operator login that manages a configured **Hub** and its **Apps**. It can open App configuration under `/admin`. Personal records and exports require a separate **User** login. On upgrade, the chosen former Admin verifies the **Recovery Kit** and creates that separate operator login. All former Admin logins become personal **Users**.
_Avoid_: Owner, superuser

**Passkey**:
A sign-in kept on a **User**'s device and unlocked with its PIN, fingerprint or face, with no password to type. It works only at the **Hub** address where it was registered. The fallback is a password plus a code from an authenticator app; a password alone never signs anyone in.
_Avoid_: Security key, biometric login, WebAuthn credential

**Sign-in Link**:
A one-time link an **Admin** hands to a **User** who has neither a **Passkey** nor an authenticator app, or lost them. With the **User**'s password it lets them in once, to set up a new one.
_Avoid_: Magic link, enrollment link, recovery link

**Restriction**:
An **Admin**'s choice that only the **Users** they name may open an **App**. Every other **User** doesn't see the **App** on their home screen and is refused when signing in to it. Without one, every **User** may open every **App**. Kept with the **App Data**, so it holds again if the **App** is **Uninstalled** and installed again, and goes with a **Purge**.
_Avoid_: Permission, ACL, allow list

**User Deletion**:
An **Admin** removing a **User** from a **Hub**. Access ends immediately. An **Admin** can undo this for 24 hours. At expiry the **Hub** records a **Deletion Tombstone Log** entry and every **App** erases everything of theirs, except items shared with others, which stay credited to "deleted user". A restored backup never brings a deleted **User** back.
_Avoid_: Account removal, offboarding

**App Author**:
Someone who builds or forks an **App** so it is fully compatible with OllinOne and publishes it to a **Source**. Not necessarily a **User** of any **Hub**.
_Avoid_: Developer, publisher, maintainer

## Apps and the Shop

**App**:
A piece of software a **Hub** runs on behalf of its **Users**, reachable only at the address the **Hub** gives it, using only the sign-in and databases the **Core** provides. Never part of the OllinOne repo itself.
_Avoid_: Plugin, service, module

**Deletion Tombstone Log**:
Encrypted history of erased **User** identifiers and erasure times kept independently of snapshots. The **Recovery Kit** backup key opens it.

**Notice**:
A signed message the **Hub** sends an **App** at the endpoint its **App Package** declares, which the **App** acknowledges once it has acted on it. The only one is **User Deletion**: the **Hub** retries until every **App** confirms, and holds the notice for an **Uninstalled** **App** until it is installed again.
_Avoid_: Webhook, event, callback

**First-party App**:
An **App** the OllinOne team builds and maintains itself, when forking an existing app would mean changing too much. Lives in its own repo and is published to the **Official Source** like any other **App**.
_Avoid_: Native app, built-in app, core app

**Help Wiki**:
The **First-party App** that serves OllinOne's own help inside every **Hub**, written by OllinOne, and kept as small as possible so it doubles as the example for **App Authors**.
_Avoid_: Docs app, manual, example app

**App Package**:
What an **App Author** publishes so a **Hub** can install an **App**: a manifest declaring what the **App** needs from the **Core**, its container image digests and assets, and a signed inventory of those files.
_Avoid_: Bundle, manifest, recipe

**Hold**:
The time an **App** is shut to everyone while the **Hub** updates it, rolls it back, restores a backup to it or replaces its passwords. Anyone who opens it sees a holding page that says when to try again, and nothing writes its **App Data**. A **Hold** ends once the **App** answers again; an update that fails, or that the **Hub** stopped during, is rolled back by the **Hub** itself, and if that fails too the **Hold** lasts until the **App Data** is brought back from its **Recovery Point**. A restore that the **Hub** stopped during is done again.
_Avoid_: Maintenance mode, maintenance gate, lock, downtime

**Automatic Update**:
The **Hub** moving an **App** to the newest version its **Source** lists, at night and without being asked. On unless the **Admin** turns it off for all **Apps**. A version that asks for more than the one installed, or that was rolled back before, waits for the **Admin**.
_Avoid_: Auto-update, unattended upgrade, background update

**Recovery Point**:
The backup of all of an **App**'s **App Data** that the **Hub** takes during the **Hold** just before it updates the **App**. Together with the earlier version's **App Package**, it is what a rollback returns to, and it is kept until the **App**'s next update has its own.
_Avoid_: Snapshot, restore point, pre-update backup

**Shop**:
The **Hub** screen where an **Admin** browses and installs **Apps** from the **Official Source** and the **Community Source**.
_Avoid_: Store, marketplace, catalog

**Source**:
A signed catalog of **App Packages** the **Shop** draws from. The **Official Source** and the **Community Source** are the only Sources. An installed **App** gets updates from its recorded Source even when both list it. Removing a listing leaves installed Apps and their data intact.
_Avoid_: Repo, registry, store

**Official Source**:
The list of **Apps** that the OllinOne team has reviewed by hand, each promoted from the **Community Source** and reviewed again at every new version.
_Avoid_: Approved shop, verified store

**Community Source**:
The list of **Apps** that any **App Author** may publish to, gated by automated checks but not reviewed by OllinOne, shown in the **Shop** marked as unreviewed.
_Avoid_: Public shop, third-party store

## Data

**App Data**:
Everything an **App** has stored: its databases and its files. Owned by the **Hub**, not the **App**, so it outlives the **App**'s installation.
_Avoid_: Volumes, app storage

**Uninstall**:
Removing an **App** from a **Hub**. The **Hub** keeps its **App Data**, secrets, **Restriction** and pending **Notices** for reinstall.
_Avoid_: Remove, delete

**Recovery Kit**:
The printed page of emergency keys and instructions an **Admin** keeps outside the **Hub**: a recovery code that resets the **Admin**'s sign-in and opens **Ingress Repair**, the backup encryption key, and, where the **Core** manages disk encryption, the disk's recovery key. Anyone in the household can use it when the **Admin** is unavailable. Without it, backups of **App Data** cannot be restored. A new one the **Admin** makes replaces the code and the backup key. A **Backup Destination** that was not connected then opens only with the earlier one until the **Hub** synchronizes it.
_Avoid_: Backup key, recovery code, recovery sheet

**Backup Destination**:
A place a **Hub** writes its nightly backups to: its own disk always, plus at most one external drive or network share and one S3-compatible bucket the **Admin** owns. Each holds the backups on its own, encrypted with the backup key from the **Recovery Kit**, and is tested before it is saved.
_Avoid_: Repository, target, backup location

**Retention**:
How long a **Backup Destination** keeps backups of an **App**'s **App Data**, by data class. Critical keeps 7 daily, 4 weekly and 12 monthly backups, and Standard 7 daily and 4 weekly. Exclude leaves files out of new backups, which only media and caches allow. The **App Package** recommends one for each database and storage area, and an **Admin** may choose another for an **App** at one destination.
_Avoid_: Backup policy, retention profile, backup schedule

**Test Restore**:
The weekly proof that a **Backup Destination**'s backups can be read back: the **Hub** checks the destination's integrity, restores one **App**'s databases, configuration and a sample of its other files from its latest backup into a scratch area and checks them, without touching the **App** itself. The **Apps** take turns. A failed **Test Restore** is a Critical **Alert**. With less than twice the sample's size free it is skipped, which is a Warning and never a pass.
_Avoid_: Restore test, backup verification, drill

**Hub Restore**:
Bringing a whole **Hub** back from a **Backup Destination** onto a freshly installed **Core**, after the machine it ran on died: once first-run setup has chosen access, an **Admin** chooses it instead of creating the first **Admin**, with the backup key from the **Recovery Kit**. **Users**, settings, installed **Apps** with their **App Data**, kept **App Data** of **Uninstalled** **Apps** and secrets all come back, and every **App** erases deleted **Users** again. The restored **Hub** keeps the access settings chosen on the fresh **Core**, not the backup's, so it may be on another domain: every **App** then comes back at that domain's addresses.
_Avoid_: Disaster recovery, full restore, migration

**Purge**:
An **Admin**'s separate action after **Uninstall** that destroys kept **App Data**, including secrets, removes its **Restriction** and drops its queued **Notices**. Historical backups expire under the retention policy.
_Avoid_: Wipe, delete data
