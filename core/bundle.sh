#!/bin/sh
# Gathers the files the Hub image carries for the machine it runs on, in
# /usr/share/ollinone/core: the updater, its systemd units, the platform's
# files, and the scripts that install them on a Core (upgrade/) or on a
# machine OllinOne shares (scoped/). Run from the repo root; needs Go.
#
#   sh core/bundle.sh <out>
set -eu

out=$1
mkdir -p "$out/systemd" "$out/platform" "$out/scoped/systemd"
out=$(cd "$out" && pwd)
(cd core/updater && CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o "$out/ollinone-update" ./cmd/ollinone-update)
cp core/upgrade/upgrade.sh "$out/"
cp core/image/core-overlay/etc/ollinone/update.env "$out/"
cp core/image/core-overlay/etc/systemd/system/ollinone-update* "$out/systemd/"
cp deploy/compose.yaml "$out/platform/"
cp -R deploy/caddy deploy/postgres deploy/valkey "$out/platform/"
cp core/scoped/install.sh core/scoped/rollback.sh "$out/scoped/"
cp core/scoped/systemd/* "$out/scoped/systemd/"
