import * as React from "react";

import { api, ApiError, type Updates } from "@/api";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Working } from "@/components/working";
import { progressText, releaseCheck } from "@/lib/release-check";
import { useAction } from "@/lib/use-action";
import { useWatch } from "@/lib/use-watch";
import { errorText } from "@/session";

/** watchEvery is how often to ask how the check stands, in ms. */
const watchEvery = 2000;

interface Followed {
  since: string;
  from: number;
}

/**
 * UpdateNow asks the Core to check for a Release and install it, and follows
 * that, or a nightly check it finds under way, to the end. An update
 * restarts the Hub, so a Hub that does not answer is only asked again.
 * Without a Core that takes requests there is no button.
 */
export function UpdateNow({ updates, onEnded }: { updates: Updates; onEnded: () => Promise<void> }) {
  // What the Hub said last, while a check is followed.
  const [live, setLive] = React.useState<Updates | null>(null);
  // The check followed: when it began by the Hub's clock, and by this device's.
  const [followed, setFollowed] = React.useState<Followed | null>(null);
  const [away, setAway] = React.useState(false);
  const [lost, setLost] = React.useState("");

  const current = live ?? updates;
  const check = releaseCheck(current, followed?.since ?? null, followed ? Date.now() - followed.from : 0);
  const underWay = check.state === "under-way";

  // look asks how the check stands. following is passed in, since a check
  // just asked for is not in this render's state yet.
  const look = async (following: Followed | null) => {
    let u: Updates;
    try {
      u = await api.updates();
    } catch (err) {
      if (err instanceof ApiError && err.fromHub && (err.status === 401 || err.status === 403)) {
        setLost(errorText(err));
        setFollowed(null);
        setLive({ ...current, run: null });
        return;
      }
      setAway(true);
      return;
    }
    const since = following?.since ?? u.run?.startedAt ?? current.run?.startedAt;
    const from = following?.from ?? Date.now();
    setAway(false);
    setLive(u);
    setFollowed(since ? { since, from } : null);
    // The rest of the screen shows the outcome too: the Release and its history.
    if (releaseCheck(u, since ?? null, Date.now() - from).state === "over") await onEnded();
  };
  useWatch(async () => {
    if (underWay) await look(followed);
  }, watchEvery);

  const ask = useAction(async () => {
    setLost("");
    let following: Followed | null = null;
    try {
      const { requestedAt } = await api.checkForUpdates();
      following = { since: requestedAt, from: Date.now() };
      setFollowed(following);
    } catch (err) {
      // The nightly check got there first: follow that one.
      if (!(err instanceof ApiError && err.code === "update_under_way")) throw err;
    }
    await look(following);
  });

  return (
    <div className="flex flex-col gap-3 empty:hidden">
      {underWay && <Working>{progressText(check, away)}</Working>}
      {check.state === "over" && (
        <Alert variant={check.ok ? undefined : "destructive"}>
          {check.text}
          {check.updated && " Reload this page to use it."}
        </Alert>
      )}
      {(ask.error || lost) && <Alert variant="destructive">{ask.error || lost}</Alert>}
      {check.state === "over" && check.updated ? (
        <Button type="button" className="self-start" onClick={() => location.reload()}>
          Reload
        </Button>
      ) : (
        updates.canCheckNow && (
          <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
            <Button type="button" disabled={ask.pending || underWay} onClick={() => void ask.run()}>
              {ask.pending || underWay ? "Working…" : "Check and update now"}
            </Button>
            <p className="text-sm text-muted-foreground">
              Installs a new Release if there is one. The Hub is then away for a few minutes.
            </p>
          </div>
        )
      )}
    </div>
  );
}
