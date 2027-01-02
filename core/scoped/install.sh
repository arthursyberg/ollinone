#!/bin/sh
# Installs OllinOne alongside the services a Debian Stable or Ubuntu LTS
# machine already runs: Scoped Host Mode (docs/adr/0020). It adds
#
#   /etc/systemd/system/ollinone*   its systemd units
#   /var/lib/ollinone               its files and settings
#   Docker objects labelled as OllinOne's
#
# and changes nothing else: not SSH, the firewall, disk encryption, Docker's
# settings, packages or other services. It checks first and refuses rather
# than make room. If a first install fails, everything is put back.
#
# Run it as root from the files in the Hub image (core/README.md):
#
#   sh ollinone-core/scoped/install.sh --hub-image <image> [options]
#
# Run it again to bring those files up to date; settings and data are kept,
# and --hub-image is then optional. Running it again also finishes an install
# that was cut off, by a power failure for example.
#
#   --hub-image IMAGE  the Hub image to start with, best pinned by digest
#   --address IPV4     serve OllinOne at this one address of the machine
#                      (default: all of them), so that a web server at
#                      another address can keep ports 80 and 443
#   --hub-name NAME    the Hub's name on the Home Network
#                      (default hub.home.arpa)
#   --wait SECONDS     how long OllinOne has to start (default 300)
set -eu
export LC_ALL=C
umask 022

here=$(cd "$(dirname "$0")/.." && pwd)
data=/var/lib/ollinone
platform=$data/platform
units=/etc/systemd/system
hub_uid=10001 # the Hub container's user and group (core/installer/target.go)

die() { echo "install: $*" >&2; exit 1; }

image="" address="" hub_name="" wait=300
while [ $# -gt 0 ]; do
	case $1 in
	--hub-image | --address | --hub-name | --wait) [ $# -ge 2 ] && [ -n "$2" ] || die "$1 needs a value" ;;
	*) die "unknown option $1; the top of $0 lists them" ;;
	esac
	case $1 in
	--hub-image) image=$2 ;;
	--address) address=$2 ;;
	--hub-name) hub_name=$2 ;;
	--wait) wait=$2 ;;
	esac
	shift 2
done
case $image in *[!A-Za-z0-9./:@_-]*) die "--hub-image $image is not an image" ;; esac
case $address in *[!0-9.]*) die "--address $address is not an IPv4 address" ;; esac
case $hub_name in *[!a-z0-9.-]* | .* | *. | -*) die "--hub-name $hub_name is not a name such as hub.home.arpa" ;; esac
case $wait in *[!0-9]*) die "--wait $wait is not a number of seconds" ;; esac

# What follows, up to "From here on", only looks.
[ "$(id -u)" = 0 ] || die "run this as root"
first=yes
[ ! -f $data/scoped-host ] || first=no
# has_env <name>: whether .env sets it. An install that was cut off may have
# left any part of .env out, so what is missing is asked of .env itself.
has_env() { grep -qs "^$1=." $platform/.env; }
[ -n "$image" ] || has_env OLLINONE_HUB_IMAGE || die "name the Hub image to start with: --hub-image <image>"

[ ! -e /opt/ollinone/compose.yaml ] || die "this machine is an OllinOne Core already, and runs only OllinOne"
# os-release sets variables of its own, so read it apart from this script's.
supported=$(
	. /etc/os-release
	case ${ID:-} in
	debian) [ "${VERSION_ID:-0}" -lt 13 ] || echo yes ;;
	ubuntu) case ${VERSION:-} in *LTS*) echo yes ;; esac ;;
	esac
)
[ "$supported" = yes ] || die "OllinOne installs alongside other services on Debian Stable (13 or newer) and Ubuntu LTS only"
"$here/ollinone-update" -probe >/dev/null 2>&1 || die "this image's programs do not run on this machine's processor, or not from this folder"
for tool in docker ip ss systemctl; do
	command -v $tool >/dev/null || die "$tool is missing; install it first (Docker: the docker.io package, or Docker's own)"
done
export DOCKER_HOST=unix:///var/run/docker.sock
systemctl is-active --quiet docker.service || die "docker.service is not running"
engine=$(docker version --format '{{.Server.Version}}') || die "Docker does not answer"
[ "${engine%%.*}" -ge 25 ] || die "Docker $engine is too old: OllinOne needs 25 or newer"
if docker compose version >/dev/null 2>&1; then
	compose="$(command -v docker) compose"
elif command -v docker-compose >/dev/null; then
	compose=$(command -v docker-compose)
else
	die "Docker Compose is missing; install it first (Debian: docker-compose, Ubuntu: docker-compose-v2)"
fi
# run_compose runs Compose as the units do: with the running Release's
# images, and nothing of this shell's environment.
run_compose() {
	env -i PATH="$PATH" HOME="${HOME:-/root}" DOCKER_HOST="$DOCKER_HOST" \
		$(grep -Es '^OLLINONE_[A-Z_]+=' $platform/release.env || true) \
		$compose --project-name ollinone --project-directory $platform "$@"
}

if [ $first = yes ]; then
	for f in $units/ollinone*; do
		[ ! -e "$f" ] || die "$f exists, and this script did not put it there"
	done
	[ ! -e $data ] || [ -z "$(find $data -mindepth 1 ! -name lost+found ! -path $data/scoped-host.new | head -n 1)" ] ||
		die "$data holds files this script did not put there"
	for label in com.docker.compose.project ollinone.instance; do
		[ -z "$(docker ps --all --quiet --filter "label=$label=ollinone")$(docker volume ls --quiet --filter "label=$label=ollinone")" ] ||
			die "Docker already has containers or volumes of a project called ollinone"
	done
else
	case $(systemctl is-active ollinone-update.service || true) in
	active | activating | deactivating) die "an update is under way: try again when it is done" ;;
	esac
fi

if [ -n "$address" ]; then
	ip -4 -o addr show | grep -qF " inet $address/" || die "$address is not an IPv4 address of this machine"
fi
# Ports 80 and 443 must be free, unless it is OllinOne that has them.
if [ -z "$(docker ps --quiet --filter label=com.docker.compose.project=ollinone --filter label=com.docker.compose.service=caddy)" ]; then
	for port in 80 443; do
		taken=$(ss -Hltn | awk '{print $4}' | while read -r at; do
			[ "${at##*:}" = $port ] || continue
			case ${at%:*} in
			"$address" | 0.0.0.0 | "*" | "[::]") echo "$at" ;;
			*) [ -n "$address" ] || echo "$at" ;;
			esac
		done | head -n 1)
		[ -z "$taken" ] || die "another service already uses port $port (at $taken). Nothing was changed.
If this machine has a second address, keep that service to one of them and give OllinOne the other with --address"
	done
fi
first_address=$address
if [ -z "$address" ] && ! has_env OLLINONE_HUB_HOSTS; then
	first_address=$(ip -4 route get 192.0.2.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p')
	[ -n "$first_address" ] || die "cannot tell this machine's address; give it with --address"
fi

# From here on things change.
if [ $first = yes ]; then
	undo() {
		status=$?
		trap - EXIT
		[ $status != 0 ] || exit 0
		echo "install: failed; removing what was installed" >&2
		if sh "$here/scoped/rollback.sh" --erase-data >&2; then
			echo "install: this machine is put back as it was" >&2
		else
			echo "install: could not remove everything; see above" >&2
		fi
		exit $status
	}
	made=no
	# The .new is of an install cut off right here.
	[ -d $data ] && ! grep -qsx made_folder=yes $data/scoped-host.new || made=yes
	mkdir -p $data
	# Whole or not at all: this file says whose folder it is.
	printf '# OllinOne shares this machine (Scoped Host Mode); written by install.sh.\nmade_folder=%s\n' $made >$data/scoped-host.new
	sync $data/scoped-host.new
	mv $data/scoped-host.new $data/scoped-host
	trap undo EXIT
	trap 'exit 130' INT TERM HUP
fi

echo "Installing OllinOne's files in $data"
install -d -m 0755 $data/bin $data/core $platform
# The Hub asks for an update now by leaving a file here.
install -d -o $hub_uid -g $hub_uid -m 0755 $data/update-request
install -m 0755 "$here/ollinone-update" $data/bin/ollinone-update.new
mv $data/bin/ollinone-update.new $data/bin/ollinone-update
install -m 0755 "$here/scoped/rollback.sh" $data/bin/rollback.sh
install -m 0644 "$here/update.env" $data/update.env
[ ! -f $platform/compose.yaml ] || cp $platform/compose.yaml $platform/compose.yaml.old
cp -R "$here/platform/." $platform/

# set_env <name> <value>: one setting in .env, replaced or added.
set_env() {
	(
		umask 077
		{ grep -v "^$1=" $platform/.env || true; echo "$1=$2"; } >$platform/.env.new
	)
	mv $platform/.env.new $platform/.env
}
[ -f $platform/.env ] || (umask 077 && : >$platform/.env)
# PostgreSQL takes its password when its volume is made, and never again. With
# a volume and no password here, compose.yaml's own is the one it has: another
# would lock the Hub out. It opens nothing by itself, as the Hub's role signs
# in over a socket only.
if ! has_env OLLINONE_DB_PASSWORD && [ -z "$(docker volume ls --quiet --filter name='^ollinone_postgres$')" ]; then
	set_env OLLINONE_DB_PASSWORD "$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n')"
fi
has_env OLLINONE_HUB_HOSTS || : "${hub_name:=hub.home.arpa}"
# Written every time: these make it Scoped Host Mode.
set_env OLLINONE_HOST_MODE scoped
# The disk's encryption is its administrator's: no key of it in the Kit.
set_env OLLINONE_DISK_ENCRYPTION host
set_env OLLINONE_CORE_DIR $data/core
set_env OLLINONE_UPDATE_REQUEST_DIR $data/update-request
set_env OLLINONE_DOCKER_GID "$(stat -L -c %g /var/run/docker.sock)"
[ -z "$image" ] || set_env OLLINONE_HUB_IMAGE "$image"
if [ -n "$hub_name$address" ]; then
	hosts=$(sed -n 's/^OLLINONE_HUB_HOSTS=//p' $platform/.env)
	: "${hub_name:=${hosts%%,*}}" "${first_address:=${hosts##*,}}"
	set_env OLLINONE_HUB_HOSTS "$hub_name,$first_address"
fi
# IPv4 only: Docker hands connections over IPv6 to Caddy as its own, and the
# Hub would take one from the internet for the Home Network.
for port in HTTP:80 HTTPS:443; do
	[ -z "$address" ] && has_env OLLINONE_${port%:*}_PUBLISH ||
		set_env OLLINONE_${port%:*}_PUBLISH "${address:-0.0.0.0}:${port#*:}:${port#*:}"
done
# On the disk before PostgreSQL makes its volume with that password.
sync $platform/.env $platform

run_compose config --quiet || die "Compose does not accept compose.yaml"
echo "Downloading the Hub and its services"
for i in $(run_compose config --images); do
	docker image inspect "$i" >/dev/null 2>&1 || docker pull --quiet "$i" || die "could not download $i"
done

echo "Installing the systemd units"
# The units in scoped/ replace the Core's of the same name.
for unit in "$here"/systemd/* "$here"/scoped/systemd/*; do
	sed "s|@COMPOSE@|$compose|" "$unit" >$data/unit.new
	install -m 0644 $data/unit.new "$units/$(basename "$unit")"
done
# systemd makes the folders it enables units in; rollback.sh removes those
# that were not there, and keeps the others even when they end up empty.
for wants in multi-user paths timers; do
	[ -d $units/$wants.target.wants ] || echo "made_wants=$wants" >>$data/scoped-host
done
systemctl daemon-reload
systemctl enable --quiet ollinone.service ollinone-update.timer ollinone-update-request.path

echo "Starting OllinOne"
systemctl restart ollinone.service || die "ollinone.service did not start"
# Every service has a health check. Compose's own word is not enough: some
# versions, such as Ubuntu 24.04's, can exit 0 when the time runs out.
healthy() {
	services=$(run_compose ps --all --format '{{.Service}} {{.State}} {{.Health}}' 2>>$data/start.log) || return 1
	[ -n "$services" ] && ! echo "$services" | grep -v ' running healthy$' >>$data/start.log
}
{ run_compose up --detach --no-build --wait --wait-timeout "$wait" >/dev/null 2>$data/start.log && healthy; } || {
	tail -n 20 $data/start.log >&2
	run_compose logs --no-color --tail 20 hub >&2 || true
	die "OllinOne did not get healthy within $wait seconds"
}
# Last, since the timer may start an update at once.
systemctl restart ollinone-update-request.path ollinone-update.timer

hosts=$(sed -n 's/^OLLINONE_HUB_HOSTS=//p' $platform/.env)
echo "Done. From your home network, open http://${hosts##*,}/setup"
echo "To remove OllinOne and everything in it: sh $data/bin/rollback.sh --erase-data"
