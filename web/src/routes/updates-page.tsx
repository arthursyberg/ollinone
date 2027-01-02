import { ArrowRight, CircleCheck, PackageCheck } from "lucide-react";
import * as React from "react";

import { api, ApiError, type AppUpdate, type Update } from "@/api";
import { Ago } from "@/components/ago";
import { LoadedView } from "@/components/loaded-view";
import { PageHeader, SectionHeading } from "@/components/page-header";
import { StatusDot } from "@/components/status-dot";
import { UpdateNow } from "@/components/update-now";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { when } from "@/lib/format";
import { useAction } from "@/lib/use-action";
import { useLoad } from "@/lib/use-load";
import { useReveal } from "@/lib/use-reveal";

const outcomes: Record<Update["outcome"], { text: string; ok: boolean }> = {
  updated: { text: "Updated", ok: true },
  "rolled-back": { text: "Failed, rolled back", ok: false },
  "rollback-failed": { text: "Failed, and rolling back failed", ok: false },
};

/** releaseName names a Release; an empty one is what the Core was installed with. */
function releaseName(v: string | null): string {
  return v ? `OllinOne ${v}` : "The Release it was installed with";
}

/**
 * UpdatesPage is the Release this Hub runs and how updating it went, and
 * whether Apps update by themselves, with the new versions not installed yet
 * and what changed in each.
 */
export function UpdatesPage() {
  const [release, reloadRelease] = useLoad(() => api.updates());
  const [apps, reloadApps] = useLoad(async () => {
    try {
      return await api.appUpdates();
    } catch (err) {
      // A Hub without App updates has nothing to offer.
      if (err instanceof ApiError && err.status === 404) return null;
      throw err;
    }
  });
  const [feedback, setFeedback] = React.useState("");
  const said = useReveal<HTMLDivElement>(feedback);

  return (
    <div className="flex flex-col gap-6">
      <PageHeader title="Updates" lede="The Release this Hub runs, and new versions of your Apps." />
      <LoadedView value={release} retry={reloadRelease}>
        {(u) => (
          <Card className="flex flex-col gap-3 p-5">
            <div className="flex items-center gap-3">
              <span className="flex size-11 shrink-0 items-center justify-center rounded-full bg-secondary">
                <PackageCheck className="size-6 text-primary" aria-hidden="true" />
              </span>
              <div className="min-w-0">
                <p className="text-sm text-muted-foreground">This Hub runs</p>
                <p className="font-display text-xl font-extrabold">
                  {releaseName(u.release)}
                </p>
              </div>
            </div>
            <p className="text-[15px] leading-relaxed text-muted-foreground">
              The Core installs OllinOne updates by itself every night, and rolls an update back if the Hub does not
              start properly with it. Debian security updates install by themselves too. Checking for updates is the
              only time the Core contacts OllinOne, and it sends nothing about you.
            </p>
            {u.checkError ? (
              <Alert variant="destructive">
                The last check for updates{u.checkedAt && <>, {when(u.checkedAt)},</>} failed: {u.checkError}
              </Alert>
            ) : (
              <p className="text-sm text-muted-foreground">
                {u.checkedAt ? <>Last checked <Ago iso={u.checkedAt} />.</> : "The Core has not checked for updates yet."}
              </p>
            )}
            <UpdateNow updates={u} onEnded={reloadRelease} />
          </Card>
        )}
      </LoadedView>

      <section aria-labelledby="app-updates" className="flex flex-col gap-3">
        <SectionHeading id="app-updates" title="App updates" />
        <div ref={said} className="empty:hidden">
          {feedback && <Alert>{feedback}</Alert>}
        </div>
        <LoadedView value={apps} retry={reloadApps}>
          {(u) => (
            <>
              {u && <AutomaticUpdates automatic={u.automatic} onSaved={reloadApps} />}
              {!u || u.updates.length === 0 ? (
                <Card className="flex items-center gap-3 p-4">
                  <CircleCheck className="size-5 shrink-0 text-primary" aria-hidden="true" />
                  <p>Every App is up to date.</p>
                </Card>
              ) : (
                <ul className="flex flex-col gap-3">
                  {u.updates.map((update) => (
                    <AppUpdateItem
                      key={update.appId}
                      update={update}
                      automatic={u.automatic}
                      onUpdated={async (text) => {
                        setFeedback(text);
                        await reloadApps();
                      }}
                    />
                  ))}
                </ul>
              )}
            </>
          )}
        </LoadedView>
      </section>

      {release.state === "loaded" && <ReleaseHistory history={release.data.history} />}
    </div>
  );
}

/** AutomaticUpdates turns updating Apps at night on or off. */
function AutomaticUpdates({ automatic, onSaved }: { automatic: boolean; onSaved: () => Promise<void> }) {
  const save = useAction(async (on: boolean) => {
    await api.setAutomaticAppUpdates(on);
    await onSaved();
  });
  return (
    <Card className="flex flex-col gap-2 p-4">
      <label className="flex min-h-11 cursor-pointer items-center gap-3">
        <input
          type="checkbox"
          checked={automatic}
          disabled={save.pending}
          onChange={(e) => void save.run(e.target.checked)}
          className="size-5 shrink-0 accent-primary"
        />
        <span className="font-semibold">Update Apps automatically at night</span>
      </label>
      <p className="text-sm text-muted-foreground">
        The Hub backs each App up first, and goes back to the earlier version if the new one does not work. A version that
        asks for more than the one you have, or that was rolled back, waits for you.
      </p>
      {save.error && <Alert variant="destructive">{save.error}</Alert>}
    </Card>
  );
}

/** AppUpdateItem is one App's new version, with its notes, for the Admin to install now. */
function AppUpdateItem({
  update: u,
  automatic,
  onUpdated,
}: {
  update: AppUpdate;
  automatic: boolean;
  onUpdated: (feedback: string) => Promise<void>;
}) {
  const action = useAction(async () => {
    await api.updateApp(u.appId, u.version);
    await onUpdated(`${u.name} was updated to ${u.version}.`);
  });
  return (
    <li>
      <Card className="flex flex-col gap-3 p-4">
        <div>
          <p className="font-display text-lg font-extrabold">{u.name}</p>
          <p className="flex flex-wrap items-center gap-1.5 text-sm text-muted-foreground">
            <span>{u.from}</span>
            <ArrowRight className="size-4" aria-label="to" />
            <span className="font-semibold text-foreground">{u.version}</span>
          </p>
        </div>
        <div className="rounded-2xl bg-secondary p-3.5">
          <p className="mb-1 text-sm font-semibold">What changed</p>
          <p className="text-[15px] leading-relaxed break-words whitespace-pre-line">
            {u.changes || "The App Author did not say what changed."}
          </p>
        </div>
        {u.waits ? (
          <Alert>Not installed automatically. {u.waits}</Alert>
        ) : (
          automatic && <p className="text-sm">The Hub installs it at night. You can also do it now.</p>
        )}
        {u.warning && <Alert>{u.warning}</Alert>}
        {action.error && <Alert variant="destructive">{action.error}</Alert>}
        <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
          <Button type="button" disabled={action.pending} onClick={() => void action.run()}>
            {action.pending ? "Updating…" : `Update to ${u.version}`}
          </Button>
          <p className="text-sm text-muted-foreground">
            The Hub backs the App up just before updating it, so the update can be rolled back from Apps. Nobody can use the App
            until the update is done.
          </p>
        </div>
      </Card>
    </li>
  );
}

/** ReleaseHistory is how each update of the Release went. */
function ReleaseHistory({ history }: { history: Update[] }) {
  return (
    <section aria-labelledby="release-history" className="flex flex-col gap-3">
      <SectionHeading id="release-history" title="Release history" />
      {history.length === 0 ? (
        <p className="text-muted-foreground">No updates yet.</p>
      ) : (
        <Card className="overflow-hidden">
          <ul className="divide-y divide-border">
            {history.map((e) => (
              <HistoryItem key={`${e.startedAt}/${e.to}`} entry={e} />
            ))}
          </ul>
        </Card>
      )}
    </section>
  );
}

function HistoryItem({ entry: e }: { entry: Update }) {
  const outcome = outcomes[e.outcome] ?? { text: e.outcome, ok: false };
  const details = e.reason ?? e.notes;
  return (
    <li className="flex gap-3 px-4 py-3">
      <StatusDot tone={outcome.ok ? "ok" : "failed"} />
      <div className="min-w-0 flex-1">
        <p className="flex flex-wrap items-center gap-1.5 font-semibold">
          <span>{releaseName(e.from)}</span>
          <ArrowRight className="size-4 text-muted-foreground" aria-label="to" />
          <span>{releaseName(e.to)}</span>
        </p>
        <p className="text-sm text-muted-foreground">
          {outcome.text}, {when(e.finishedAt)}
        </p>
        {details && <p className="mt-1 text-sm break-words whitespace-pre-line">{details}</p>}
      </div>
    </li>
  );
}
