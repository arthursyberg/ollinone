#!/bin/bash
# Tests, under a real systemd, that an installed Core learns to take the
# Hub's update requests from core/upgrade/upgrade.sh, and that each request
# starts exactly one run: also when the run fails, cannot start, or one is
# already under way.
#
#   core/test/update-request/run.sh <hub image>
#
# The Core is a container of systemd's own Debian, privileged and thrown away
# after. Docker, docker-compose and, once the upgrade put the real one in
# place, ollinone-update are stand-ins. Takes about half a minute.
set -euo pipefail

hub_image=$1
repo=$(cd "$(dirname "$0")/../../.." && pwd)
work=$(mktemp -d)
name=ollinone-update-request-test-$$
cleanup() {
	docker rm --force "$name" "$name-hub" >/dev/null 2>&1 || true
	docker image rm "$name" >/dev/null 2>&1 || true
	rm -rf "$work"
}
trap cleanup EXIT

fail() {
	echo "FAIL: $*" >&2
	docker exec "$name" journalctl --no-pager --lines 40 >&2 || true
	exit 1
}
pass() { echo "PASS $*"; }
core() { docker exec "$name" "$@"; }
ask() { docker exec --user 10001:10001 "$name" touch /var/lib/ollinone/update-request/request; }
runs() { core sh -c 'cat /var/log/runs 2>/dev/null | wc -l' | tr -d ' '; }
updater() { core systemctl show --property ActiveState --value ollinone-update.service; }
# wait_for <what> <command...>: up to 10 seconds.
wait_for() {
	local what=$1; shift
	for _ in $(seq 50); do "$@" && return 0; sleep 0.2; done
	fail "$what"
}
taken() { ! core test -e /var/lib/ollinone/update-request/request; }
idle() { [[ $(updater) == inactive || $(updater) == failed ]]; }
running() { [ "$(updater)" = activating ]; }
# is-system-running fails when degraded, which a container always may be.
booted() { [[ $(core systemctl is-system-running 2>/dev/null) =~ ^(running|degraded)$ ]]; }
listening() { core systemctl is-active --quiet ollinone-update-request.path; }
# fake_updater <shell>: what the updater does from now on, once logged.
fake_updater() {
	printf '#!/bin/sh\necho run >>/var/log/runs\n%s\n' "$1" >"$work/fake"
	chmod 755 "$work/fake"
	docker cp --quiet "$work/fake" "$name:/usr/local/sbin/ollinone-update"
	core truncate --size 0 /var/log/runs 2>/dev/null || core touch /var/log/runs
}
# one_run <when>: the request was taken and started one run, and only one.
one_run() {
	wait_for "$1: the request was not taken" taken
	wait_for "$1: the run did not end" idle
	sleep 1 # time for a loop to show
	[ "$(runs)" = 1 ] || fail "$1: $(runs) runs, want 1"
	listening || fail "$1: the Core stopped listening"
	pass "$1: one request, one run"
}

# An installed Core from before requests.
units=core/image/core-overlay/etc/systemd/system
mkdir -p "$work/etc" "$work/opt"
cp "$repo/$units/ollinone.service" "$repo/$units/ollinone-update.service" "$repo/$units/ollinone-update.timer" "$work/etc/"
printf '[Service]\nType=oneshot\nRemainAfterExit=yes\nExecStart=/usr/bin/test ! -e /broken\n' >"$work/etc/docker.service"
echo "# the old one" >"$work/opt/compose.yaml"
printf 'OLLINONE_SSH_DIR=/var/lib/ollinone/ssh\n' >"$work/opt/.env"
printf '#!/bin/sh\necho "$*" >>/var/log/compose\n' >"$work/docker-compose"
cat >"$work/Dockerfile" <<'EOF'
FROM debian:trixie-slim
RUN apt-get update -q && apt-get install -y -q --no-install-recommends systemd
COPY etc/ /etc/systemd/system/
COPY opt/ /opt/ollinone/
COPY --chmod=755 docker-compose /usr/bin/docker-compose
RUN mkdir -p /etc/ollinone /var/lib/ollinone /var/lib/docker && touch /etc/ollinone/update.env \
    && systemctl enable ollinone.service
CMD ["/lib/systemd/systemd"]
EOF
docker build --quiet --tag "$name" "$work" >/dev/null
docker create --name "$name-hub" "$hub_image" >/dev/null
docker run --detach --name "$name" --privileged --cgroupns private --tmpfs /run --tmpfs /tmp "$name" >/dev/null
wait_for "systemd did not boot" booted

docker cp --quiet "$name-hub:/usr/share/ollinone/core" "$work/core"
docker cp --quiet "$work/core" "$name:/root/ollinone-core"

fake_updater "sleep 30"
core systemctl start --no-block ollinone-update.service
wait_for "the stand-in updater did not start" running
if core sh /root/ollinone-core/upgrade.sh >"$work/out" 2>&1; then fail "upgraded during an update"; fi
grep -q "under way" "$work/out" || fail "refused for another reason: $(cat "$work/out")"
core grep -q "the old one" /opt/ollinone/compose.yaml || fail "a refused upgrade changed the Core"
core systemctl stop ollinone-update.service
pass "upgrade: refuses during an update"

for _ in 1 2; do core sh /root/ollinone-core/upgrade.sh >"$work/out" 2>&1 || fail "upgrade.sh: $(cat "$work/out")"; done
[ "$(core grep -c '^OLLINONE_UPDATE_REQUEST_DIR=/var/lib/ollinone/update-request$' /opt/ollinone/.env)" = 1 ] || fail "upgrade: .env"
core grep -q '^OLLINONE_SSH_DIR=/var/lib/ollinone/ssh$' /opt/ollinone/.env || fail "upgrade: .env lost a setting"
core cmp /root/ollinone-core/platform/compose.yaml /opt/ollinone/compose.yaml || fail "upgrade: compose.yaml"
core cmp /root/ollinone-core/ollinone-update /usr/local/sbin/ollinone-update || fail "upgrade: the updater"
[ "$(core stat -c %u:%g:%a /var/lib/ollinone/update-request)" = 10001:10001:755 ] || fail "upgrade: the request directory"
core tail -n 1 /var/log/compose | grep -q ' up ' || fail "upgrade: the platform was not started again"
listening || fail "upgrade: the Core does not listen"
pass "upgrade: twice, to the same result"

fake_updater "sleep 1"
ask
one_run "a run that succeeds"

fake_updater "exit 1"
ask
one_run "a run that fails"

fake_updater "sleep 4"
core systemctl start --no-block ollinone-update.service
wait_for "the nightly run did not start" running
ask
one_run "a request during the nightly run"

fake_updater ""
docker exec --user 10001:10001 "$name" mkdir -p /var/lib/ollinone/update-request/request/odd
one_run "a request that is a directory"

fake_updater ""
core touch /broken
core systemctl stop docker.service
ask
wait_for "without Docker: the request was not taken" taken
sleep 1
[ "$(runs)" = 0 ] || fail "without Docker: the updater ran"
listening || fail "without Docker: the Core stopped listening"
core rm /broken
pass "without Docker: the request is taken, nothing loops"

fake_updater ""
docker restart --time 5 "$name" >/dev/null
wait_for "systemd did not boot again" booted
ask
one_run "after a restart of the Core"
echo "All update request checks passed."
