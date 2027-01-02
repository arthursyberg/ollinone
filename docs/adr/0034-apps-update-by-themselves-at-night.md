# Apps update by themselves at night

Extends [ADR 0010](0010-app-updates-roll-back-by-restoring-a-pre-update-backup.md) and [ADR 0025](0025-an-app-is-held-while-it-is-updated.md), which say how an App update goes and how it is rolled back. Until now one began only when an Admin asked for it, while the Core has always updated its Release by itself (ADR 0008).

Once a night, at 03:00 in the Hub's time zone (`OLLINONE_APP_UPDATES_AT`), the Hub fetches the Sources and updates each installed App to the newest version its own Source lists. That is between the nightly backup and the Core's 04:00 restart for Debian updates. It is on by default, also on Hubs that existed before. One setting turns it off for all Apps. Updating and rolling back by hand work the same either way, and take the same steps: signature, checker, room on the disk, Hold, Recovery Point, health check, rollback.

## What the Hub does not decide alone

These stay on offer, with the reason, until an Admin updates by hand:

* **A version that asks for more** than the one installed (`apppackage.Wider`): a new database, database server, extension or storage area, another address, or fewer backups. New kinds of need, such as hardware or capabilities, belong in that function when they come.
* **A version that was rolled back**, by the Hub or an Admin (`app_undone_versions`). It is recorded before the new version first starts, so one that takes the Hub down with it is not tried again either. A newer version is tried, and one that works clears the record.
* **An App that is stopped, held or unhealthy.** The Hub could not tell whether the new version works, or going back might fail and leave shut what limped along before.
* **An App with no way back**, whose installed version's package the Hub neither kept nor finds in its Source (ADR 0010).

Without internet, and while the Core changes the Release, updates wait and go on afterwards: a Release that is rolled back puts the Hub's database back, which must not forget an App update. Any other failure before something changed, such as a download, is tried again the next night. It raises no Alert, and the Updates screen says it.

A night the Hub was off is caught up with when it runs again, or a machine that is switched off at night would never update. A Hub just restored from a backup waits for the next night.

## Alerts

An automatic rollback is a Critical Alert, for an App (`app_update_rolled_back`) and a Release (`update_rolled_back`). So now is an App's rollback that fails (`app_rollback_failed`), which used to show only as the Warning `app_unhealthy`.

## Considered Options

- **Update as soon as a Source lists a version.** Rejected: it shuts Apps while people use them.
- **Leave the Community Source out**, as nobody reviews it. Rejected: the spec has updates on for every App, and the Admin accepted unreviewed versions at install. Its versions are signed and checked, and wait as above.
- **Ask an Admin for major versions.** Left for the release that adds version pinning.

## Consequences

- The time is a deployment setting, like the nightly backup's, and not a Maintenance Window an Admin chooses.
- A Hub that gets this knows of a version rolled back before only while its Alert is open; that App then waits for an Admin. A version an Admin rolled back by hand earlier is tried once more.
- If the Core restarts the Hub during an App update, the update is rolled back with an Alert, and that version waits for an Admin.
