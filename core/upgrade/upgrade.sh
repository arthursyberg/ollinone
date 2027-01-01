#!/bin/sh
# Brings an installed Core's own files up to those of the Release it runs.
#
# A Release holds only container images, so ollinone-update can never replace
# itself, its systemd units or compose.yaml. The Hub image carries them
# instead, with this script: that way they come from the same signed,
# digest-pinned Release the Core already runs, not from another download. An
# Admin runs it once, as root, over SSH with the Repair Key (core/README.md):
#
#   docker cp ollinone-hub-1:/usr/share/ollinone/core /root/ollinone-core
#   sh /root/ollinone-core/upgrade.sh
#
# It restarts the Hub and its services, not the Apps. Running it again does
# no harm, so if it stops half way, run it again.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
platform=/opt/ollinone
requests=/var/lib/ollinone/update-request
hub_uid=10001 # the Hub container's user and group (core/installer/target.go)

die() { echo "upgrade: $*" >&2; exit 1; }

[ "$(id -u)" = 0 ] || die "run this as root"
[ ! -e /var/lib/ollinone/scoped-host ] || die "OllinOne shares this machine with other services: run $here/scoped/install.sh instead"
[ -f "$platform/compose.yaml" ] && [ -f "$platform/.env" ] || die "this machine is not an OllinOne Core: $platform is missing"
case $(systemctl is-active ollinone-update.service || true) in
active | activating | deactivating) die "an update is under way: try again when it is done" ;;
esac
# Before changing anything, check the updater runs on this machine's
# processor and Compose accepts the new file.
"$here/ollinone-update" -probe >/dev/null || die "the updater in this image does not run on this Core"
docker-compose --project-name ollinone --project-directory "$platform" --file "$here/platform/compose.yaml" config --quiet ||
	die "Compose does not accept the new compose.yaml; nothing was changed"

echo "Installing the updater and its systemd units"
install -m 0755 "$here/ollinone-update" /usr/local/sbin/ollinone-update.new
mv /usr/local/sbin/ollinone-update.new /usr/local/sbin/ollinone-update
for unit in "$here"/systemd/*; do
	install -m 0644 "$unit" /etc/systemd/system/
done
install -d -o "$hub_uid" -g "$hub_uid" -m 0755 "$requests"

echo "Installing the platform's files (the old compose.yaml is kept as compose.yaml.old)"
cp "$platform/compose.yaml" "$platform/compose.yaml.old"
cp -R "$here/platform/." "$platform/"

systemctl daemon-reload
systemctl enable ollinone-update.timer ollinone-update-request.path
systemctl restart ollinone-update-request.path
# Last: this is what tells the Hub that the Core takes its requests.
grep -q '^OLLINONE_UPDATE_REQUEST_DIR=' "$platform/.env" ||
	printf '\nOLLINONE_UPDATE_REQUEST_DIR=%s\n' "$requests" >>"$platform/.env"

echo "Restarting the Hub and its services"
systemctl restart ollinone.service
echo "Done. The Hub's Updates screen can now check for updates; give the Hub a minute to start."
