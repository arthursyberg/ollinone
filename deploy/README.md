# Running the platform

One command starts the Hub, its PostgreSQL and Caddy (from the repo root):

```sh
docker compose -f deploy/compose.yaml up -d --build
```

Open `http://<Core IP>/setup` from home. The first page guides device trust.
Choose Home Network only, Tunnel only or both on the local HTTPS page.
All three options offer Hub Restore before creating accounts.

## How the pieces fit

- **Caddy** publishes HTTP for bootstrap and local HTTPS for browser access. It
  starts from `caddy/boot.json`, which only opens its admin API on a Unix
  socket in the `caddy-admin` volume that only the Hub and Caddy mount.
  (Caddy joins every App's network, and its admin API has no
  authentication, so it must not listen on a network.) Everything else
  (its servers and routes) is pushed by the Hub through Caddy's admin API (`POST /load` with the full config, built from Hub state)
  on every Hub start and whenever an App is installed. Each load replaces
  Caddy's servers and can drop a request that arrives meanwhile, so what
  changes while people work does not go through it: an App is held by a file
  in the `app-holds` volume, which Caddy only reads (ADR 0025).
- **Apps** are started by the Hub through the Docker socket, which is mounted
  into the Hub. Each App gets its own network, joined by its containers,
  Caddy and PostgreSQL, and is served at `https://<app>.<domain>` on the selected routes. Inside the Core, the Hub reaches every App (health checks, Notices),
  and Apps' servers reach the Hub's issuer, over plain HTTP at Caddy's
  `http://caddy:8082`, which is never published: an App reaches it at
  `http://<the Hub's own name>:8082`, and each App at its home address
  `<app>.<OLLINONE_APP_DOMAIN>`.
  Docker objects the Hub creates are named after the Compose project and
  labelled `ollinone.instance=<project>` and `ollinone.app=<App id>`. Docker
  copies an image's labels onto its containers, so the Hub blanks an App
  image's `com.docker.compose.*` and `ollinone.*` labels, and never takes a
  container labelled `ollinone.app` for one of the platform's.
- **PostgreSQL** holds the Hub's own state and, in databases of their own,
  every App's. It joins every App's network so Apps reach their own
  databases; only the Hub's role may open the Hub's database, and only over
  the socket the two share.
  Migrations in `internal/store/migrations` run on Hub start.
  Apps that declare another major version than this server's get their
  databases on a server of that major, which the Hub runs itself as
  `<project>-postgres<major>` (container and volume, labelled
  `ollinone.platform=postgres<major>`) while any App has App Data there. See
  `docs/adr/0023-apps-run-on-the-postgres-major-they-declare.md`.
  An App that asks for an isolated instance, or for an extension the other
  servers lack, gets a server of its own,
  `<project>-postgres<major>-<hash of the App's id>`. The label
  `ollinone.isolated-for` on its container and volume names the App. See
  `docs/adr/0029-an-app-may-have-a-postgres-instance-of-its-own.md`.
- **Backups** are restic snapshots, encrypted with the backup encryption key from
  the Recovery Kit (kept next to the secrets key in the `hub-secrets` volume),
  written to the `<project>-backups` volume on the Hub's disk. Each night the
  Hub streams every App's PostgreSQL databases (with `pg_dump`, run inside the
  container of the PostgreSQL server that holds each) and Redis databases into restic, which runs in
  short-lived containers without network, saves every App's file-storage
  volumes, then takes a snapshot of Apps' secrets that names all of those. The
  Hub's own database and secrets key go in it too. Each database and each
  file-storage volume is a restic snapshot tagged `ollinone-part`, sharing its `set=` tag with the backup it
  belongs to (see `docs/adr/0026-databases-stream-into-backups.md`). Only
  SQLite databases, in storage of class `database`, take working space: the
  `backup-staging` volume holds a copy of one at a time, and a backup fails
  rather than take the last twentieth of that disk (at most 1 GiB).
  Each destination keeps 7 daily, 4 weekly and 12 monthly backups of the Hub's
  own state and of App Data that is Critical, 7 daily and 4 weekly of App Data
  that is Standard, and leaves out media and caches that are set to Exclude:
  as the App Package says, or as the Admin chooses in the Hub (Backups) for an
  App and destination (see `docs/adr/0031-retention-goes-by-data-class.md`).
  With the key, the
  repository opens with plain restic (`restic -r <path> snapshots`). A new
  Recovery Kit replaces the key: the Hub gives each destination the new one and
  removes every other restic key there. One that is away keeps its key, and a
  Warning says which Kit it needs, until it is connected again (see
  `docs/adr/0037-a-new-recovery-kit-replaces-the-backup-key.md`).
- **Backup Destinations** off the machine are added in the Hub (Backups):
  an external drive or network share, and an S3-compatible bucket. Each is
  its own restic repository with the same key, and each nightly backup runs
  restic once per destination (see
  `docs/adr/0010-each-backup-destination-gets-its-own-restic-run.md`). A
  drive (found by its label in `/dev/disk/by-label`), an NFS or SMB share,
  or a folder in `OLLINONE_BACKUP_HOST_FOLDERS` is mounted by Docker into a
  volume made for each restic run and removed after it; restic writes to
  `ollinone-backups/` there. A bucket is reached over Docker's default
  bridge network, the only time the backup runner has a network. The SMB
  password and the bucket's secret key are sealed with the Hub's secrets key
  in its database. After the nightly backup, each destination not tested for
  `OLLINONE_BACKUP_TEST_EVERY` gets `restic check` and a test restore of one
  App, each in turn, from its latest backup: its dumps stream into a scratch
  database, its secrets open, and its configuration and a sample of its other
  files, at most 256 MiB, restore into a scratch volume that restic verifies
  and where its SQLite databases are checked. It runs at the lowest CPU and I/O
  priority. With less than twice the sample's size free on Docker's disk it is
  skipped, with a Warning, and tried again after the next nightly backup (see
  `docs/adr/0036-a-test-restore-reads-a-bounded-sample.md`).
- **Restoring a whole Hub** onto a fresh Core is offered in first-run setup,
  in place of creating the first Admin: with the backup encryption key from
  the Recovery Kit and the drive, share or bucket the Hub backed up to, the
  Hub restarts, loads the latest backup's state (database, secrets key,
  backup key) before anything reads it, then makes every App's databases and
  volumes again, restores their App Data and starts the installed Apps (see
  `docs/adr/0011-a-whole-hub-restore-restarts-the-hub.md`).

## Settings

Set these in the environment of `docker compose` (or a `.env` file next to
`compose.yaml`).

| Variable | Default | Meaning |
|---|---|---|
| `OLLINONE_HUB_HOSTS` | `hub.home.arpa` | Comma-separated names or IP addresses of the Hub inside the Core. Its first name is the one Apps' servers reach the Hub's issuer by. |
| `OLLINONE_HOME_NETWORKS` | *(see below)* | Comma-separated CIDRs counted as the home network. |
| `OLLINONE_DB_PASSWORD` | `hub` | Password of the Hub's PostgreSQL user. The Hub signs in over a Unix socket only it shares with PostgreSQL; `postgres/pg_hba.conf` refuses this user over the network, which every App can reach. |
| `OLLINONE_HTTPS_PUBLISH` | `0.0.0.0:443:443` | Docker port publishing for Caddy's local HTTPS. Browser origins require port 443. Keep it on IPv4: Docker makes every visitor over IPv6 look like the Home Network. |
| `OLLINONE_HTTP_PUBLISH` | `0.0.0.0:80:80` | Docker port publishing for Caddy's Core address. Keep it on IPv4 too. |
| `OLLINONE_HUB_IMAGE` | `ollinone/hub:dev` | Hub image to run. |
| `OLLINONE_POSTGRES_IMAGE` / `OLLINONE_VALKEY_IMAGE` / `OLLINONE_CADDY_IMAGE` | see `compose.yaml` | PostgreSQL, Valkey and Caddy images to run. On a Core, these and `OLLINONE_HUB_IMAGE` come from the running Release (see `core/README.md`). |
| `OLLINONE_POSTGRES_16_IMAGE` / `OLLINONE_POSTGRES_17_IMAGE` | pinned in the Hub | The image the Hub runs a PostgreSQL server of that major from, when an App needs it and the shared server is another major. |
| `OLLINONE_POSTGRES_16_ISOLATED_IMAGE` / `OLLINONE_POSTGRES_17_ISOLATED_IMAGE` | pinned in the Hub | The image of Apps' isolated PostgreSQL instances of that major. It must have pgvector, and the C library of the image before it: PostgreSQL's data does not move between Alpine and Debian images. |
| `OLLINONE_APP_DOMAIN` | first name in `OLLINONE_HUB_HOSTS` | Apps' home addresses inside the Core are `<app>.<domain>`; also used locally unless a canonical or Tunnel domain is selected. |
| `OLLINONE_OFFICIAL_SOURCE_KEY` / `OLLINONE_COMMUNITY_SOURCE_KEY` | unset | Trusted Minisign Ed25519 public key for each Source, base64 line only. Obtain independently from the maintainer. An unset key prevents that Source from listing Apps. [Sign and migrate packages](../docs/app-package.md#publishing-a-signed-package) before upgrading. |
| `OLLINONE_OFFICIAL_SOURCE` / `OLLINONE_COMMUNITY_SOURCE` | OllinOne's fixed addresses (see `internal/sources`) | Git URLs of the Sources the Shop lists; `off` leaves one out. A path on the Hub's disk must be a bare repository. |
| `OLLINONE_SOURCES_REFRESH_INTERVAL` | `1h` | How often the Hub fetches both Sources again, so new Apps and versions appear on their own. An App installed from the Community Source switches to the Official Source once promoted there, keeping its App Data. |
| `OLLINONE_APP_START_TIMEOUT` | `3m` | How long a new App may take to pass its health check before its install is rolled back. |
| `OLLINONE_CHECK_INTERVAL` | `30s` | How often the Hub checks each App's health and the data disk's free space. An App that fails three checks in a row raises an Alert. |
| `OLLINONE_DISK_ALERT_PERCENT` | `80` | Warn above this percentage. Higher values still warn above 80%. Above 95% is always Critical. |
| `OLLINONE_DOCKER_GID` | `999` | Group id that owns the Docker socket; the Hub joins it to start Apps. |
| `OLLINONE_DOCKER_SOCKET` | `/var/run/docker.sock` | The Docker socket on the machine. |
| `OLLINONE_CLOUDFLARED_IMAGE` | a pinned `cloudflare/cloudflared` | The cloudflared image the Hub runs for the Tunnel. |
| `OLLINONE_TUNNEL_CHECK_TIMEOUT` | `30s` | How long a new Cloudflare Tunnel may take to connect before the Hub gives up and saves nothing. |
| `OLLINONE_SETUP_TOKEN_LIFETIME` | `10m` | How long the one-time link that carries the Admin's browser to the local HTTPS setup page works during first-run setup, and how long a change of token or domain, from settings or Tunnel Repair, waits for a browser to reach the Hub before everything goes back. |
| `OLLINONE_TUNNEL_REPAIR_AFTER` | `5m` | How long the Tunnel must stay disconnected before the Hub raises an Alert and offers Ingress Repair over local HTTPS, on the home network. |
| `OLLINONE_INTERNET_CHECK` | `github.com:443,region1.v2.argotunnel.com:7844` | Comma-separated `host:port` addresses the Hub tries to connect to, sending nothing, to tell an Internet Outage from other problems: while none answers, the Shop and backups to a bucket pause without an Alert. `off` never looks. |
| `OLLINONE_BACKUP_AT` | `02:30` | Time of day (HH:MM, in `TZ`) of the nightly backup. |
| `OLLINONE_APP_UPDATES_AT` | `03:00` | Time of day (HH:MM, in `TZ`) at which the Hub updates Apps by itself, unless an Admin turned that off. A night it missed is caught up with. |
| `OLLINONE_NOTICE_RETRY_MIN` | `30s` | How long the Hub waits before sending an App a notice it did not acknowledge again; the wait doubles at each failure, up to an hour. |
| `OLLINONE_BACKUP_MAX_AGE` | `24h` | How long the Hub may go without a successful backup to a destination before it raises an Alert. |
| `OLLINONE_BACKUP_TEST_EVERY` | `168h` | How often each Backup Destination is checked and test-restored from, after the nightly backup. |
| `OLLINONE_BACKUP_HOST_FOLDERS` | `/media,/mnt` | Comma-separated folders of the machine in which an Admin may pick a folder (where a drive or share is already mounted) as a Backup Destination. |
| `OLLINONE_UPDATE_RESERVE_MB` | `512` | Disk space, in MB, that updating an App must leave free besides the App's recovery point. With less, the update is refused and the App runs on. |
| `TZ` | *(UTC)* | The Hub's time zone, such as `America/Chicago`, for the time of the nightly backup and App updates. |
| `OLLINONE_CORE_DIR` | *(empty volume)* | Folder the Core installer leaves files in for the Hub, mounted read-only. If it holds `disk-recovery-key`, the Recovery Kit includes that key, unless `OLLINONE_DISK_ENCRYPTION` is `host`. A Core sets it to `/var/lib/ollinone/core`. |
| `OLLINONE_DISK_ENCRYPTION` | `core` | Who manages encryption of the data disk: `core` puts its recovery key in the Recovery Kit, `host` (the machine's own administrator) never does. |
| `OLLINONE_SSH_DIR` | *(empty volume)* | One of the two Core folders the Hub may write: it keeps the SSH key for repairs there as `authorized_keys`, which the Core's sshd reads. A Core sets it to `/var/lib/ollinone/ssh`; elsewhere nothing reads it. |
| `OLLINONE_UPDATE_REQUEST_DIR` | *(empty volume, not used)* | The other Core folder the Hub may write: it leaves an Admin's request to update now there, which the Core takes. A Core sets it to `/var/lib/ollinone/update-request`; where it is not set, the Hub does not offer to update now. |
| `OLLINONE_HOST_MODE` | `appliance` | `scoped` where OllinOne shares the machine with other services (Scoped Host Mode, `core/scoped/install.sh` sets it): the Hub then takes no Repair Key and never touches SSH. |
| `OLLINONE_SSH_SETUP_WINDOW` | `1h` | How long after the first Admin is created first-run setup still offers its optional SSH key step, which needs no second factor. Afterwards the key is set in settings. |

The Hub process itself also reads `OLLINONE_DATABASE_URL`, `OLLINONE_LISTEN`,
`OLLINONE_CADDY_ADMIN`, `OLLINONE_CADDY_INTERNAL`, `OLLINONE_INSTANCE`,
`OLLINONE_APP_HOLDS_DIR` (the folder it shares with Caddy, where a file named
after an App has Caddy answer with the holding page; without it a Hold loads
a new Caddy config instead),
`OLLINONE_TRUSTED_PROXIES`,
`OLLINONE_SOURCES_CACHE`, `OLLINONE_DATA_DISK_PATH`, `OLLINONE_DISK_RECOVERY_KEY_FILE`,
`OLLINONE_BACKUP_KEY_FILE` and `OLLINONE_BACKUP_STAGING_DIR`, which
`compose.yaml` sets or defaults, and `OLLINONE_UPDATE_STATUS_FILE`
(default `/run/ollinone/core/updates.json`, the Core's update status) (see `cmd/hub/config.go`).
The Hub and Caddy have health checks. The Hub is healthy once it has
configured Caddy and reaches its database (`GET /api/v1/health` answers 200);
a Core rolls back an update whose containers do not get healthy.

## Local setup and device trust

Point `hub.home.arpa` and `*.hub.home.arpa` at the Core IP on your
router. For a single device without wildcard DNS, map the Hub and each
App name (for example `notes.hub.home.arpa`) to the Core IP in its hosts
file. No DNS API credential is needed.

From a trusted console at the Core, verify the SHA-256 fingerprint independently.

```sh
docker compose -f deploy/compose.yaml exec -T caddy cat /data/caddy/pki/authorities/local/root.crt | openssl x509 -noout -fingerprint -sha256
```

Compare with `openssl x509 -in ollinone-hub-root.crt -noout -fingerprint -sha256`
on the device before installing. Never trust the download on HTTP alone.
Import only that verified root into the device's trusted authorities for
websites. Anyone with its private key could impersonate other sites.
Open `https://hub.home.arpa/setup`. Stop on any certificate warning.
Use the same root for every App. For each additional local device, open
`http://<Core IP>/trust` and repeat enrollment.
Keep the caddy-data volume safe and remove retired roots from all devices.

## Recommended local domain

After setup, open Settings → Tunnel from local HTTPS as the Admin.
Choose a dedicated domain for the household. When using both routes,
use the same domain as the Tunnel. The Hub uses one HTTPS issuer at
`https://hub.<domain>/oidc` on both routes.

1. Enter the domain and the Core IP. Copy the generated records into
   the home DNS resolver. For example, with IPv4 use the following
   private view. Keep the public Tunnel records separate.

   ```dns
   hub.family.example. 30 IN A 192.168.1.20
   *.family.example. 30 IN A 192.168.1.20
   ```

2. Obtain a fresh acme-dns registration with an empty HTTPS POST to
   `https://auth.acme-dns.io/register`. Keep the response private.
   Set a public CNAME from `_acme-challenge.family.example.` to the
   returned `fulldomain`. Leave this CNAME in place. Delegation lets
   that service authorize certificates for the domain and its wildcard.
   Only delegate a domain intended for this household.
3. Verify the private records from a home device and wait for the public
   CNAME to resolve. Enter just the registration's `subdomain`, `username`
   and `password` in the Hub. Never enter a registrar or zone API key.
   Issuance discloses the wildcard to public certificate transparency logs.
4. Sign in again at the new address if the domain changed. The original
   local HTTPS Hub name and trusted root still work for troubleshooting.
   A failed order leaves the previous certificate and sessions intact.
   To replace a delegation, update its CNAME and issue again. Remove
   unused delegations from public DNS when moving domains.

## Optional Tunnel

Choose Tunnel for remote use. Cloudflare can see requests on that route.
Enter the token and domain on local HTTPS. Add the displayed Cloudflare
routes and open the public Hub from outside to check them before finishing
locally. For both routes, point `hub.<domain>` and `*.<domain>` locally
at the Core and keep the public records on Cloudflare. For Tunnel-only
access sign in again at the public address after setup. Existing Tunnel
installations keep their settings and stay Tunnel-only on upgrade.

The Hub runs cloudflared itself, as a container named `<project>-cloudflared`
on the platform's `hub` network (`OLLINONE_PLATFORM_NETWORK`, set by
`compose.yaml`), labelled `ollinone.instance=<project>`. It connects out to
Cloudflare and needs no published port. Cloudflare sends every request for
`hub.<domain>` and `*.<domain>` to Caddy's plain-HTTP server for the tunnel,
`http://caddy:8081`, which is never published. Nothing turns the Tunnel
off. Remove the cloudflared container before `docker compose down`, or the
network cannot be removed.

## When nobody can reach the Hub

Once the Tunnel has been down for `OLLINONE_TUNNEL_REPAIR_AFTER`, open
`http://<Core IP>/tunnel-repair` at home. It leads to
`https://hub.home.arpa/tunnel-repair`, which a device can open once it finds
that name and trusts the Core, as in local setup above. Only there, type the
recovery code from the Recovery Kit: it can reset the Admin, so the Hub refuses
it over plain HTTP. Local HTTPS needs port 443, which a Core installed before
Local access publishes only after `core/upgrade/upgrade.sh`. Either give the Tunnel a new token, or turn on Local access,
which needs neither the internet nor Cloudflare. Then point `hub.<domain>` and
`*.<domain>` at the Core in the router's local DNS and trust the Core on each
device, as above. Local access stays on once the Tunnel is back.

## The home network

The Tunnel steps of first-run setup, at the Core's own address, are only
reachable from the home network, and only until the first Admin exists.
Requests through the Tunnel are never from the home network. A request is from the home network when its client
address is in one of these ranges (unless `OLLINONE_HOME_NETWORKS` replaces
them):

- loopback: `127.0.0.0/8`, `::1/128`
- private: `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, IPv6 unique local `fc00::/7`
- link-local: `169.254.0.0/16`, `fe80::/10`

Carrier-grade NAT (`100.64.0.0/10`, also used by VPN overlays) is not home by
default; add it if your home network uses it. The client address is the one
Caddy reports in `X-Forwarded-For`, believed only from the hosts in
`OLLINONE_TRUSTED_PROXIES` (Caddy); a client cannot claim an address. Requests
that came through Cloudflare Tunnel (they carry `Cf-Connecting-Ip`) are never
from the home network, even though the tunnel connects from a private address.
