#!/usr/bin/env bash
# Replay the legacy contract only on an isolated copy of its historical source.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
hub=$(cd "$here/../.." && pwd)
repos=$(cd "${2:-$hub/..}" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
unset OLLINONE_HUB_IMAGE TEST_DATABASE_URL TRIPS_IMAGE TRIPS_RELEASE_IMAGE
archive() {
    mkdir "$tmp/$1"
    git -C "$2" archive "$3" | tar -xf - -C "$tmp/$1"
    cd "$tmp/$1"
    echo "$1 $3"
}
sources() {
    archive official "$repos/ollinone-official-source" a3a73b1ac3b561145c155291c2d999c27bb2bdcd
    archive community "$repos/ollinone-community-source" 5c8fb1a1c7a6d046418e2002d68d92f691aaa5f2
}
platform() {
    archive hub "$hub" ed6595b1a38a3c7e77ed0e0d3c80986cecae7919
    cp "$here/testdata/household_test.go" test/integration/
}
case "${1:-}" in
    packages)
        sources
        platform
        go test -count=1 ./...
        test -z "$(find "$tmp/official/apps" -name ollinone.yaml)"
        echo 'Official Source empty'
        for app in calendar spending trips; do
            go run ./cmd/ollinone-package-check "$tmp/community/apps/$app"
        done
        ;;
    shop)
        sources
        cp -R "$tmp/community/apps/calendar" "$tmp/official/apps/"
        for source in official community; do
            git -C "$tmp/$source" init -q
            git -C "$tmp/$source" add apps
            git -C "$tmp/$source" -c user.name=Fixture -c user.email=test@example.invalid -c commit.gpgsign=false commit -qm "Synthetic catalog"
        done
        export BASELINE_OFFICIAL="$tmp/official/.git" BASELINE_COMMUNITY="$tmp/community/.git"
        platform
        go test -tags integration -count=1 -v ./test/integration -run '^TestPreUpgradeShop$'
        ;;
    household)
        platform
        go test -tags integration -count=1 -parallel 2 -v ./test/integration -run '^Test(PreUpgradeHousehold|FirstRunSetupCreatesTheFirstAdminAndRecoveryKit|RecoveryKitCodeGetsAnAdminPastALostSecondFactor|TunnelRepairIsOnlyForTheHomeNetwork|AdminsReplaceAndRemoveTheSSHKeyInSettings|RecoveryKitHoldsTheDiskRecoveryKeyOnACore|AnAdminChangesTheTunnelsTokenAndDomain)$'
        ;;
    journeys)
        platform
        go test -tags integration -count=1 -parallel 2 -timeout 90m -v ./test/integration -run '^Test(AWholeHubIsRestoredOntoAFreshCore|AnAdminRestrictsAnAppToChosenUsers|TheShopListsBothSourcesAndFindsApps|AnAdminAsksTheCoreToUpdateNow|TheCoreUpdatesItselfAndRollsBackAReleaseThatFailsToStart|AdminApprovesAnUpdateAndRollsItBack|UninstallKeepsAppDataAndReinstallPicksItUp|BackupsGoOffTheMachineAndAreTestRestored|ACommunityAppPromotedToOfficialKeepsItsAppData|MainTasksTouch320|MainTasksKeyboard1280)$'
        ;;
    calendar)
        archive calendar "$repos/ollinone-official-calendar" e60179905fbcc58b4326153f7d69ac6faf7020c0
        npm ci
        npm test -- test/events.test.ts test/sharing.test.ts test/notices.test.ts
        ;;
    spending)
        archive spending "$repos/ollinone-official-spending" 5d54807620c28a2639e143ed7bfa00b4f9d9b25c
        export MIX_ENV=test
        mix deps.get --check-locked
        mix assets.build
        mix test test/private_test.exs test/sharing_test.exs test/exports_test.exs test/user_deletion_shared_test.exs
        ;;
    trips)
        archive trips "$repos/ollinone-official-trips" 43387b5e86cf9eaa0334fb3befa22850860f54be
        npm ci
        npm test -- test/trips.spec.ts test/sharing.spec.ts test/private-bookings.spec.ts test/user-deletion.spec.ts
        ;;
    *) echo "usage: $0 packages|shop|household|journeys|calendar|spending|trips [repositories-directory]" >&2; exit 2 ;;
esac
