#!/bin/sh
# Takes OllinOne off a machine it shares (Scoped Host Mode), leaving the
# machine as it was before install.sh: removes OllinOne's systemd units, its
# Docker containers, networks and volumes, and /var/lib/ollinone.
#
#   sh /var/lib/ollinone/bin/rollback.sh --erase-data
#
# That destroys every App's App Data and the Hub's own backups on this
# machine, so it must be asked for. If it stops half way, run it again.
set -eu
export LC_ALL=C

die() { echo "rollback: $*" >&2; exit 1; }

# owned <list command...>: what Docker has of that kind for OllinOne.
owned() {
	for label in com.docker.compose.project ollinone.instance; do
		docker "$@" --quiet --filter "label=$label=ollinone"
	done | sort -u
}

# In a function, since this removes the file it is read from. Every path
# removed is written out: none depends on a variable being set.
main() {
	[ "$(id -u)" = 0 ] || die "run this as root"
	[ -f /var/lib/ollinone/scoped-host ] || die "OllinOne is not installed alongside other services on this machine"
	[ "$*" = --erase-data ] || die "this destroys every App's data, the Hub's Users and settings, and the backups kept on this machine.
First check that a Backup Destination off this machine has a recent backup and that you have the Recovery Kit.
Then run: sh $0 --erase-data"
	export DOCKER_HOST=unix:///var/run/docker.sock
	docker version >/dev/null 2>&1 || die "Docker does not answer; nothing was removed"

	echo "Stopping OllinOne"
	for unit in ollinone-update-request.path ollinone-update.timer ollinone-update-request.service ollinone-update.service ollinone.service; do
		[ ! -e "/etc/systemd/system/$unit" ] || systemctl stop "$unit"
	done

	echo "Removing its containers, networks and volumes"
	containers=$(owned ps --all)
	images=$([ -z "$containers" ] || docker inspect --format '{{.Config.Image}}' $containers | sort -u)
	# The Hub first: it starts containers of its own.
	hub=$(docker ps --all --quiet --filter label=com.docker.compose.project=ollinone --filter label=com.docker.compose.service=hub)
	[ -z "$hub" ] || docker rm --force --volumes $hub >/dev/null
	containers=$(owned ps --all)
	[ -z "$containers" ] || docker rm --force --volumes $containers >/dev/null
	networks=$(owned network ls)
	[ -z "$networks" ] || docker network rm $networks >/dev/null
	volumes=$(owned volume ls)
	[ -z "$volumes" ] || docker volume rm $volumes >/dev/null

	echo "Removing its systemd units and files"
	# Not systemctl disable: it also removes the folder a unit was enabled
	# in once that is empty, even one that was there, and empty, before.
	rm -f /etc/systemd/system/multi-user.target.wants/ollinone.service \
		/etc/systemd/system/timers.target.wants/ollinone-update.timer \
		/etc/systemd/system/paths.target.wants/ollinone-update-request.path \
		/etc/systemd/system/ollinone.service \
		/etc/systemd/system/ollinone-update.service \
		/etc/systemd/system/ollinone-update.timer \
		/etc/systemd/system/ollinone-update-request.service \
		/etc/systemd/system/ollinone-update-request.path \
		/var/lib/systemd/timers/stamp-ollinone-update.timer
	for wants in $(sed -n 's/^made_wants=//p' /var/lib/ollinone/scoped-host); do
		# Another service may have been enabled there since.
		rmdir "/etc/systemd/system/$wants.target.wants" 2>/dev/null || true
	done
	systemctl daemon-reload
	systemctl reset-failed 'ollinone*' 2>/dev/null || true
	# A folder that was there before, such as a disk's mount point, stays.
	made=$(sed -n 's/^made_folder=//p' /var/lib/ollinone/scoped-host)
	# scoped-host goes last, so a rollback that stops half way can run again.
	find /var/lib/ollinone -xdev -mindepth 1 -depth ! -path /var/lib/ollinone/lost+found ! -path /var/lib/ollinone/scoped-host -delete
	rm -f /var/lib/ollinone/scoped-host
	[ "$made" != yes ] || rmdir /var/lib/ollinone

	echo "Done. OllinOne is removed."
	[ -z "$images" ] || printf 'Docker keeps the images OllinOne ran; remove those you do not use with docker image rm:\n%s\n' "$images"
}
main "$@"
exit
