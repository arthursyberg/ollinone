# An Admin asks the Core to update through a request file

Extends ADR 0008, which stays as it is: the Core updates the platform, from outside the Hub.

An Admin who knows a Release is out should not have to wait for the night. The Updates screen now has a button for it, but the Hub still only asks. It leaves an empty file, `request`, in a directory of its own on the Core, `/var/lib/ollinone/update-request`. A systemd path unit notices it, and a small service removes it and starts the same `ollinone-update.service` the nightly timer starts. The Core picks the Release, checks its signature and rolls it back, exactly as at night. Nothing in the file is read, so a Hub that was taken over gains nothing here: the most it can do is make the Core look for a Release early.

The request is removed by a unit of its own, before the update starts, so a run that fails, or cannot start because Docker is down, never leaves a request that starts it again. systemd holds one run at a time: a request during the nightly run joins it.

The updater writes the run under way, step by step, and the end of the last one into the status file the Hub already reads. The Hub cannot hold this itself, since the update restarts it. The Hub waits up to 15 seconds for the Core to take the request, and withdraws it if nobody does, so the Admin gets a plain refusal and no update starts hours later. It takes one request a minute, and none during a run.

## Which Cores can be asked

A Release holds only container images, so it cannot bring an installed Core the new units, updater or `compose.yaml`. The Hub knows whether its Core can be asked from `OLLINONE_UPDATE_REQUEST_DIR`: the installer that puts the units in place writes it to the Core's `.env`, and `compose.yaml` hands it to the Hub. Without it the button is not shown, the API refuses, and the Core updates every night as before.

An Admin brings an older Core up to date once, over SSH with the Repair Key, with files the Hub image carries for this (`/usr/share/ollinone/core`, see `core/README.md`). They come from the signed, digest-pinned Release the Core already runs, so nothing else has to be downloaded or trusted.

## Considered Options

- **The Hub starts the updater through the Docker socket**, with a privileged container that calls systemd. Rejected: it works on any Core, but it makes an escape from the container the normal way to update, and moves starting an update into the Hub, against ADR 0008.
- **The Hub sends the Release to install.** Rejected: the Core would have to distrust it anyway. Asking says enough.
- **Reuse the Repair Key's directory**, so older Cores need no new mount. Rejected: they need the new units either way, and a directory that decides who is root should hold nothing else.
- **The path unit starts `ollinone-update.service` directly**, which removes the request itself. Rejected: when the updater cannot start, the request stays and systemd starts it again until its limit, after which the Core stops listening.
- **Let the Hub upgrade the Core's files by itself.** Rejected: a Hub that rewrites the Core's updater is the Hub updating itself, with nothing left outside to roll it back.

## Consequences

- The Hub may write two directories on the Core instead of one (ADR 0013).
- `core/upgrade/upgrade.sh` replaces `compose.yaml`, the updater and its units as a whole. Whatever a later change needs from installed Cores goes the same way, and still needs an Admin to run it.
