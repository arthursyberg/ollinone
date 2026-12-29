# Household before the MVP · #100

This is a historical measurement. `run.sh` archives exact Git commits into
temporary directories, adds the historical tests there and cleans up on exit.
It accepts no Hub address or backup. Use a disposable local Docker engine.
Keep the sibling repositories under one directory with their original names.
Pass that directory as the optional second argument when using worktrees.
Use complete clones containing the pinned revisions.

```sh
# From the Hub repository. On Docker Desktop set OLLINONE_DOCKER_GID=0.
test/baseline/run.sh packages
test/baseline/run.sh household
test/baseline/run.sh shop
test/baseline/run.sh calendar
test/baseline/run.sh spending
test/baseline/run.sh trips
test/baseline/run.sh journeys
```

Run each separately. Failure exits nonzero. Use Go, Node 24+, Docker with
Compose v2 and Git. Spending uses Mix and OTP from its .tool-versions.
Trips requires Cargo and Playwright Chromium. For `journeys` use Linux with
Chromium, the [integration prerequisites](../integration/README.md) and
a Docker daemon that can reach host loopback. Dependency downloads need
network access. Never commit raw test logs, browser storage or credentials.

## Fixture and comparison

| Stage | Observable checks |
| --- | --- |
| Fresh | A new stack completes the stub Tunnel handshake. The claiming browser sees setup open with restore offered. The first Admin receives a Recovery Kit. A separate encrypted Core fixture supplies a synthetic disk key. |
| Populated | Ana enables TOTP, invites Bo and promotes Bo, who enrolls a second factor. Cy and Dee join as personal Users. Restart the Hub. Setup stays closed. Recover Ana, verify privileged pages remain blocked until enrollment, verify all four roles and reject reuse of the code. The restore capability flag can stay true on a configured Hub. |
| Populated with Apps, Linux | `TestAnAdminRestrictsAnAppToChosenUsers` checks launcher and OIDC access before and after restriction. `TestAWholeHubIsRestoredOntoAFreshCore` creates two Notes packages, keeps the second uninstalled, queues a deletion and restores an external backup to a fresh stack. Compare subjects, retained files and records, pending deletion and reinstalled data through the API. These tests create independent households. |
| Source comparison | Check the empty Official catalog and validate all three Community packages. In temporary Git repositories only, copy Calendar into Official too. Expect exactly one Calendar listing marked Official and both remaining Apps marked Unreviewed. This simulates promotion without publishing it. |

## Capture results

One run per case on macOS 26.4.1 arm64, Docker 29.10.1, Go 1.26.3,
Node 26.0.0, Mix 1.20.5 / OTP 29. Postgres 17.12, Caddy 2.11.9 and Valkey
9.2.1. The script records full revisions. Counts exclude build steps.

| Component and revision | Result |
| --- | --- |
| Core and Hub ed6595b | 17 Go packages passed. Setup, the four-person restart and recovery (45.40 s), lost-factor reset, disk key inclusion, Repair Key replacement/removal remote repair denial and token/domain change passed (7/7 running Hub checks). |
| Official a3a73b1 and Community 5c8fb1a | Empty Official and 3/3 Community package checks passed. The running Shop passed the promotion and review-label comparison in 42.99 s. |
| Calendar e601799 · 0.4.0 | 31/31 native event, sharing and Notice tests passed in 53.70 s. |
| Spending 5d54807 · 0.2.0 | 28/28 native privacy, sharing, export and shared deletion tests passed in 58.9 s. |
| Trips 43387b5 · 0.1.0 | Package passed. Native trip, sharing, private booking and deletion tests skipped because Cargo was unavailable. |

The first Docker Desktop attempt failed on socket permissions. The rerun used
group 0. The original two-Source integration test failed before listing Apps
because the daemon could not push to the temporary loopback registry.
Remaining Linux journeys, full native suites, appliance installation,
physical replacement, WAN loss, live Cloudflare and multi-device theme
checks were skipped. Release acceptance and migration remain unmeasured.

## Checks against the MVP

Replay the pinned tests only to reproduce history. For a candidate run the
current integration and App suites on both clean and upgraded households.
Treat every superseded behavior below as a negative check, including after
restart and restore. Old successful responses must fail even through direct
API calls. No compatibility switch should restore them.

| Area | Compatible, keep checking | Superseded, verify removal in candidate |
| --- | --- | --- |
| Core and Ingress (#02–06, #31) | Appliance boot, Repair Key replace/remove, Tunnel repair only from home, failed token leaves working route, domain change revokes old sessions | Reject mandatory Tunnel and no-local-CA assumptions. Complete local setup offline. Restore saved Ingress without silently substituting the replacement Tunnel. |
| Identity (#07–12) | Recovery code rotation, lost factor enrollment, personal subject IDs, ownership, sharing and Restrictions | Prevent password-only login, combined operator/personal access, promotion and sole Admin removal. Exercise concurrent API requests, UI, direct App URLs and exports. Require explicit operator selection and verified recovery. Test interrupted upgrade and old session revocation. |
| Shop and storage (#13–22) | Source precedence and warnings, older packages, isolated databases, kept secrets, Restrictions, deletion undo and shared attribution | Reject invalid signatures, destructive Uninstall including a purge flag, stale deleted data on restore and access before pending Notices complete. Purge separately. |
| Operations (#23–35) | Independent destinations, manual updates, Core startup recovery, App rollback, Alerts and kept-data restore | Reject automatic updates disabled by default, unbounded staging, incomplete backups counted as healthy, rollback with mismatched data and silent reopening after stale history. |
| Apps (#41, #45) | Preserve Calendar editing, recurrence and selective sharing, Trips collaboration and private bookings, Spending privacy, sharing, export and deletion. Run each full native suite and its scripts/seam2.sh against the candidate. | Deny Admin access to records, cross-User exports and restricted direct access. Check restored shares against original personal subjects. |
