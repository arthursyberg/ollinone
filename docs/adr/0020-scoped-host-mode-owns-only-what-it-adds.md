# Scoped Host Mode owns only what it adds

A Core runs only OllinOne, and OllinOne owns its SSH, firewall, updates and disk. A household that already has a Debian or Ubuntu server wants OllinOne next to what runs there. In Scoped Host Mode OllinOne owns three things: its systemd units, `/var/lib/ollinone`, and Docker objects labelled `com.docker.compose.project=ollinone` or `ollinone.instance=ollinone`. Installing adds only those, and rolling back removes exactly those, so nothing of the machine's has to be saved and put back.

`core/scoped/install.sh` comes in the Hub image with the Core's own files, so both kinds of machine run the same platform, updater and Releases. It checks everything before it changes anything, and refuses rather than makes room: for a taken port, a missing Docker, or files and Docker objects it did not make. A first install that fails is rolled back. The units may write only to `/var/lib/ollinone` (`ProtectSystem=strict`).

The Hub is told with `OLLINONE_HOST_MODE=scoped`. It then refuses a Repair Key everywhere, in setup too, because no sshd reads it and who logs in is the administrator's choice. `OLLINONE_DISK_ENCRYPTION=host` keeps a disk key out of the Recovery Kit.

## Considered Options

- **Installing Docker as well.** Rejected: that adds packages, firewall rules and a daemon the administrator did not choose, and could not be undone without guessing who else uses it by then.
- **Moving to other ports when 80 and 443 are taken.** Rejected: browsers reach the Hub and Apps at port 443, and a proxy in front would make every visitor look like the Home Network. `--address` gives OllinOne an address of its own instead.
- **Keeping App Data on rollback.** Rejected: the Hub does not make App containers again from leftover volumes, so a later install would find broken Apps. Hub Restore from a Backup Destination is the way back, and rollback asks for `--erase-data` because of it.
- **Listening on IPv6.** Rejected for now: Docker hands those connections to Caddy from its own bridge address, which the Hub counts as the Home Network. On a server with a public IPv6 address, strangers could run first-run setup. The same holds for an ordinary Core whose router lets IPv6 in, so every Core publishes ports 80 and 443 on IPv4 only.

## Consequences

- A Core installed before that keeps publishing on IPv6 until an Admin runs `upgrade.sh` (`core/README.md`): a Release holds images only, never `compose.yaml`. The Hub cannot shut those visitors out by itself, because the machine's own browser and home devices on IPv6 arrive from the same bridge address as strangers do.
- Containers, Apps included, can reach the machine's own services as any container there can. A Core's sshd shuts out Docker's addresses; here that is the administrator's to decide.
- App Data is encrypted only if the disk with Docker's storage is.
- Docker's default address pools hold about 30 networks, one for each App, unless the administrator widens them.
