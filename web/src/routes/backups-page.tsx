import { Cloud, HardDrive, type LucideIcon, Network, Plus, Usb } from "lucide-react";
import * as React from "react";

import { api, type AppRetention, type Backup, type Backups, type Destination, type DestinationKind, type Omission, omittedBy } from "@/api";
import { Ago } from "@/components/ago";
import { BucketFields, ExternalFields, externalKinds } from "@/components/destination-fields";
import { ConfirmButton } from "@/components/dialog";
import { LoadedView } from "@/components/loaded-view";
import { RecoveryKitPrompt } from "@/components/prompt-card";
import { PageHeader, SectionHeading } from "@/components/page-header";
import { RetentionList } from "@/components/retention";
import { StatusDot, type Tone, toneOf } from "@/components/status-dot";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import { Select } from "@/components/ui/select";
import { Working } from "@/components/working";
import { backupGlance, testRestoreGlance, testRestoreSummary } from "@/lib/backup-status";
import { when } from "@/lib/format";
import { olderKitText } from "@/lib/older-kits";
import { omittedText } from "@/lib/retention";
import { useAction } from "@/lib/use-action";
import { useFormFocus } from "@/lib/use-form-focus";
import { useLoad } from "@/lib/use-load";
import { cn } from "@/lib/utils";

interface BackupsData {
  backups: Backups;
  destinations: Destination[];
  filesystems: string[];
  retention: AppRetention[];
  /** App names by id, Uninstalled Apps whose data is kept included. */
  names: Map<string, string>;
  kitOutdated: boolean;
}

async function loadBackups(): Promise<BackupsData> {
  const [backups, { apps }, { keptData }, dests, { retention }, kit] = await Promise.all([
    api.backups(),
    api.allApps(),
    api.keptData(),
    api.destinations(),
    api.retention(),
    // The Recovery Kit prompt is a nudge: the screen works without it.
    api.recoveryKit().catch(() => null),
  ]);
  const names = new Map<string, string>();
  for (const a of apps) names.set(a.id, a.name);
  for (const k of keptData) names.set(k.appId, `${k.name} (Uninstalled)`);
  return {
    backups,
    destinations: dests.destinations,
    filesystems: dests.filesystems,
    retention,
    names,
    kitOutdated: !!kit && !kit.backupKeySaved && !!kit.backupKey,
  };
}

/**
 * Feedback is what the last action on the screen did. at is where it was
 * asked for, and so where it is told: "now" for the buttons at the top, a
 * Backup Destination's name or a backup's id. id tells one action from the
 * next, whose text may be the same.
 */
type Feedback = { id: number; at: string; text: string; ok: boolean } | null;

/** Done records an action that changed backups: it reloads the screen, then says what happened. */
type Done = (at: string, text: string, ok?: boolean) => Promise<void>;

/**
 * BackupsPage shows where backups go, with how the last backup to each
 * Backup Destination and the last Test Restore from it went, and the
 * backups on the Hub's disk, each of which can restore an App.
 */
export function BackupsPage() {
  const [data, reload] = useLoad(loadBackups);
  const [feedback, setFeedback] = React.useState<Feedback>(null);
  const done: Done = async (at, text, ok = true) => {
    await reload();
    setFeedback({ id: Date.now(), at, text, ok });
  };
  const clear = () => setFeedback(null);
  return (
    <div className="flex flex-col gap-6">
      <PageHeader
        title="Backups"
        lede="Every night the Hub backs up all Apps' data and its own state, encrypted, to its own disk and to every place below."
      />
      <LoadedView value={data} retry={reload}>
        {(d) => <BackupsBody data={d} feedback={feedback} clear={clear} done={done} reload={reload} />}
      </LoadedView>
    </div>
  );
}

function BackupsBody({
  data,
  feedback,
  clear,
  done,
  reload,
}: {
  data: BackupsData;
  feedback: Feedback;
  clear: () => void;
  done: Done;
  reload: () => Promise<void>;
}) {
  const describe = (name: string) => data.destinations.find((d) => d.name === name)?.description ?? name;
  // What the last one said goes first: it would read as what this one did.
  const backUp = useAction(async () => {
    clear();
    test.setError("");
    await api.takeBackup();
    const waiting = (await api.destinations()).destinations.filter((d) => d.pausedSince);
    await done(
      "now",
      waiting.length === 0
        ? "Backup taken."
        : `Backup taken. Without internet it did not go to ${waiting.map((d) => d.description).join(" and ")} yet.`,
    );
  });
  const test = useAction(async () => {
    clear();
    backUp.setError("");
    const { results } = await api.testRestore();
    const summary = testRestoreSummary(results, describe);
    await done("now", summary.text + (summary.ok ? "" : " See below."), summary.ok);
  });
  const sampleName = (app: string) => (app === "hub" ? "the Hub's own state" : (data.names.get(app) ?? app));
  const external = data.destinations.find((d) => d.name === "external");
  const bucket = data.destinations.find((d) => d.name === "bucket");
  const hubDiskBackup = backupGlance(data.backups);

  return (
    <>
      {data.kitOutdated && <RecoveryKitPrompt />}

      {hubDiskBackup.state === "failed" && (
        <Alert variant="destructive">The last backup failed: {hubDiskBackup.error}</Alert>
      )}

      <div className="flex flex-col gap-2">
        <div className="flex flex-wrap gap-2">
          <Button type="button" disabled={backUp.pending || test.pending} onClick={() => void backUp.run()}>
            {backUp.pending ? "Backing up…" : "Back up now"}
          </Button>
          <Button
            type="button"
            variant="secondary"
            disabled={backUp.pending || test.pending}
            onClick={() => void test.run()}
          >
            {test.pending ? "Test-restoring…" : "Test restore now"}
          </Button>
        </div>
        {backUp.pending && <Working>Backing everything up. This can take a few minutes.</Working>}
        {test.pending && <Working>Test-restoring a sampled App from each place. This can take a few minutes.</Working>}
        {(backUp.error || test.error) && <Alert variant="destructive">{backUp.error || test.error}</Alert>}
        <Said at="now" feedback={feedback} />
      </div>

      <section aria-labelledby="destinations" className="flex flex-col gap-3">
        <SectionHeading
          id="destinations"
          title="Where backups go"
          lede="Keep a copy off this machine too, in case it dies. Every week the Hub restores a sampled App from each place, to prove the backups work."
        />
        <ul className="flex flex-col gap-3">
          {data.destinations.map((d) => (
            <DestinationItem
              key={d.name}
              d={d}
              filesystems={data.filesystems}
              sampleName={sampleName}
              feedback={feedback}
              done={done}
            />
          ))}
          {!external && (
            <AddDestination name="external" label="Add a drive or share" icon={Usb} feedback={feedback}>
              {(close) => <ExternalForm filesystems={data.filesystems} onCancel={close} done={done} />}
            </AddDestination>
          )}
          {!bucket && (
            <AddDestination name="bucket" label="Add a bucket" icon={Cloud} feedback={feedback}>
              {(close) => <BucketForm onCancel={close} done={done} />}
            </AddDestination>
          )}
        </ul>
      </section>

      <section aria-labelledby="retention" className="flex flex-col gap-3">
        <SectionHeading
          id="retention"
          title="How long backups are kept"
          lede="12 months keeps the last backup of each of 7 days, 4 weeks and 12 months. 4 weeks keeps 7 days and 4 weeks. Databases and configuration are always backed up, and kept as long as the App's files."
        />
        <RetentionList retention={data.retention} destinations={data.destinations} names={data.names} reload={reload} />
      </section>

      <section aria-labelledby="on-disk" className="flex flex-col gap-3">
        <SectionHeading
          id="on-disk"
          title="Backups on the Hub's disk"
          lede="Each can restore the Apps it still holds."
        />
        {data.backups.backups.length === 0 ? (
          <p className="text-muted-foreground">No backups yet.</p>
        ) : (
          <Card className="overflow-hidden">
            <ul className="divide-y divide-border">
              {data.backups.backups.map((b) => (
                <BackupItem key={b.id} backup={b} names={data.names} feedback={feedback} done={done} />
              ))}
            </ul>
          </Card>
        )}
      </section>
    </>
  );
}

/** Said is the last action's feedback, if it was asked for at this place. */
function Said({ at, feedback }: { at: string; feedback: Feedback }) {
  if (feedback?.at !== at) return null;
  return <Alert key={feedback.id} variant={feedback.ok ? "default" : "destructive"}>{feedback.text}</Alert>;
}

const kindIcons: Record<DestinationKind, LucideIcon> = {
  "hub-disk": HardDrive,
  folder: HardDrive,
  drive: Usb,
  nfs: Network,
  smb: Network,
  s3: Cloud,
};

function capitalize(s: string): string {
  return s.charAt(0).toUpperCase() + s.slice(1);
}

/**
 * DestinationItem is one Backup Destination with its last backup and last
 * Test Restore at a glance, and, for those an Admin added, changing or
 * removing it.
 */
function DestinationItem({
  d,
  filesystems,
  sampleName,
  feedback,
  done,
}: {
  d: Destination;
  filesystems: string[];
  sampleName: (app: string) => string;
  feedback: Feedback;
  done: Done;
}) {
  const [editing, setEditing] = React.useState(false);
  const focus = useFormFocus(editing);
  const saved: Done = async (at, text) => {
    setEditing(false);
    await done(at, text);
  };
  const Icon = kindIcons[d.kind] ?? HardDrive;
  const backup = backupGlance(d);
  const test = testRestoreGlance(d);
  return (
    <li>
      <Card className="flex flex-col gap-3 p-4">
        <div className="flex items-center gap-3">
          <span className="flex size-10 shrink-0 items-center justify-center rounded-full bg-secondary">
            <Icon className="size-5 text-primary" aria-hidden="true" />
          </span>
          <p className="min-w-0 flex-1 font-semibold break-words">{capitalize(d.description)}</p>
        </div>
        <dl className="grid gap-2 sm:grid-cols-2">
          <Glance label="Last backup" tone={toneOf(backup.state)}>
            {backup.state === "never" && "None yet"}
            {backup.state === "ok" && <Ago iso={backup.at} />}
            {backup.state === "paused" && (
              <>
                Waiting for the internet since <Ago iso={backup.at} />
                <span className="block text-muted-foreground">
                  The next one is taken by itself once it is back.{" "}
                  {backup.lastSuccessAt ? <>Last good: <Ago iso={backup.lastSuccessAt} /></> : "No good backup here yet"}
                </span>
              </>
            )}
            {backup.state === "failed" && (
              <>
                Failed <Ago iso={backup.at} />: {backup.error}
                <span className="block text-muted-foreground">
                  {backup.lastSuccessAt ? <>Last good: <Ago iso={backup.lastSuccessAt} /></> : "No good backup here yet"}
                </span>
              </>
            )}
          </Glance>
          <Glance label="Last test restore" tone={toneOf(test.state)}>
            {test.state === "never" && "Not tested yet"}
            {test.state === "ok" && (
              <>
                <Ago iso={test.at} />
                <span className="block text-muted-foreground">{capitalize(sampleName(test.app))} came back intact</span>
              </>
            )}
            {test.state === "skipped" && (
              <>
                Skipped <Ago iso={test.at} />: {test.reason}
                <span className="block text-muted-foreground">
                  {test.lastPassedAt ? <>Last passed: <Ago iso={test.lastPassedAt} /></> : "Not tested yet"}
                </span>
              </>
            )}
            {test.state === "failed" && (
              <>
                Failed <Ago iso={test.at} />: {test.error}
                {test.skipped && <span className="block text-muted-foreground">Not tested again since: {test.skipped}</span>}
              </>
            )}
          </Glance>
        </dl>
        {!!d.olderKits?.length && (
          <Alert>
            Not synchronized with your new Recovery Kit yet. The backups here open only with {olderKitText(d.olderKits)}: keep that Kit. Once
            this place is connected, the Hub synchronizes it by itself.
          </Alert>
        )}
        {d.name !== "hub-disk" &&
          (editing ? (
            <div ref={focus.form} className="border-t border-border pt-4">
              {d.name === "external" ? (
                <ExternalForm filesystems={filesystems} current={d} onCancel={() => setEditing(false)} done={saved} />
              ) : (
                <BucketForm current={d} onCancel={() => setEditing(false)} done={saved} />
              )}
            </div>
          ) : (
            <div className="flex flex-wrap gap-2">
              <Button ref={focus.opener} type="button" variant="outline" size="sm" onClick={() => setEditing(true)}>
                Edit<span className="sr-only"> {d.description}</span>
              </Button>
              <ConfirmButton
                variant="outline"
                size="sm"
                title="Stop backing up here?"
                question={`Backups no longer go to ${d.description}. The backups already there stay.${
                  d.olderKits?.length ? ` They open only with ${olderKitText(d.olderKits)}: keep that Kit.` : ""
                }`}
                confirmLabel="Stop backing up here"
                pendingLabel="Stopping…"
                confirm={async () => {
                  await api.removeDestination(d.name);
                  await done(d.name, `Backups no longer go to ${d.description}.`);
                }}
              >
                Stop backing up here<span className="sr-only">: {d.description}</span>
              </ConfirmButton>
            </div>
          ))}
        <Said at={d.name} feedback={feedback} />
      </Card>
    </li>
  );
}

function Glance({
  label,
  tone,
  children,
}: {
  label: string;
  tone: Tone;
  children: React.ReactNode;
}) {
  return (
    <div className="rounded-2xl bg-secondary px-3.5 py-2.5 text-[15px] leading-snug">
      <dt className="flex items-start gap-2.5 text-sm font-semibold text-muted-foreground">
        <StatusDot tone={tone} />
        {label}
      </dt>
      <dd className={cn("pl-5 break-words", tone === "failed" && "text-destructive")}>{children}</dd>
    </div>
  );
}

/** AddDestination is a button that opens the form adding a Backup Destination. */
function AddDestination({
  name,
  label,
  icon: Icon,
  feedback,
  children,
}: {
  name: Destination["name"];
  label: string;
  icon: LucideIcon;
  feedback: Feedback;
  children: (close: () => void) => React.ReactNode;
}) {
  const [open, setOpen] = React.useState(false);
  const focus = useFormFocus(open);
  return (
    <li className="flex flex-col gap-2">
      {open ? (
        <Card ref={focus.form} className="flex flex-col gap-3 p-4">
          <h3 className="flex items-center gap-2 font-display text-lg font-extrabold">
            <Icon className="size-5 text-primary" aria-hidden="true" />
            {label}
          </h3>
          {children(() => setOpen(false))}
        </Card>
      ) : (
        <button
          ref={focus.opener}
          type="button"
          onClick={() => setOpen(true)}
          className="flex min-h-14 w-full cursor-pointer items-center gap-3 rounded-2xl border-2 border-dashed border-input px-4 py-3 text-left font-semibold hover:bg-secondary"
        >
          <Plus className="size-5 text-primary" aria-hidden="true" />
          {label}
        </button>
      )}
      <Said at={name} feedback={feedback} />
    </li>
  );
}

/**
 * DestinationForm sends a Backup Destination's settings to the Hub, which
 * reaches it and checks it before saving anything.
 */
function DestinationForm({
  name,
  children,
  onCancel,
  onSaved,
}: {
  name: "external" | "bucket";
  children: React.ReactNode;
  onCancel: () => void;
  onSaved: () => Promise<void>;
}) {
  const save = useAction(async (settings: Record<string, string>) => {
    await api.setDestination(name, settings);
    await onSaved();
  });
  return (
    <form
      className="flex flex-col gap-4"
      onSubmit={(e) => {
        e.preventDefault();
        const settings: Record<string, string> = {};
        for (const [k, v] of new FormData(e.currentTarget).entries()) if (typeof v === "string") settings[k] = v;
        void save.run(settings);
      }}
    >
      {children}
      {save.error && <Alert variant="destructive">{save.error}</Alert>}
      <div className="flex flex-wrap items-center gap-2">
        <Button type="submit" disabled={save.pending}>
          {save.pending ? "Testing…" : "Test and save"}
        </Button>
        <Button type="button" variant="ghost" disabled={save.pending} onClick={onCancel}>
          Cancel
        </Button>
      </div>
      {save.pending && <Working>The Hub is reaching it and checking it can write there.</Working>}
    </form>
  );
}

/** ExternalForm adds or replaces the drive or share Backup Destination. */
function ExternalForm({
  filesystems,
  current,
  onCancel,
  done,
}: {
  filesystems: string[];
  current?: Destination;
  onCancel: () => void;
  done: Done;
}) {
  const [kind, setKind] = React.useState<DestinationKind>(current?.kind ?? "drive");
  const kindId = React.useId();
  return (
    <DestinationForm
      name="external"
      onCancel={onCancel}
      onSaved={() => done("external", "The Hub reached it, checked it and will back up there every night.")}
    >
      <div className="flex flex-col gap-2">
        <Label htmlFor={kindId}>What is it?</Label>
        <Select id={kindId} name="kind" value={kind} onChange={(e) => setKind(e.target.value as DestinationKind)}>
          {externalKinds.map((k) => (
            <option key={k.kind} value={k.kind}>
              {k.label}
            </option>
          ))}
        </Select>
      </div>
      <ExternalFields kind={kind} filesystems={filesystems} current={current} />
    </DestinationForm>
  );
}

/** BucketForm adds or replaces the S3-compatible bucket Backup Destination. */
function BucketForm({
  current,
  onCancel,
  done,
}: {
  current?: Destination;
  onCancel: () => void;
  done: Done;
}) {
  return (
    <DestinationForm
      name="bucket"
      onCancel={onCancel}
      onSaved={() => done("bucket", "The Hub reached the bucket, checked it and will back up there every night.")}
    >
      <input type="hidden" name="kind" value="s3" />
      <BucketFields current={current} />
    </DestinationForm>
  );
}

const backupKinds: Record<Backup["kind"], string> = {
  nightly: "Nightly",
  "on-demand": "On demand",
  "pre-update": "Just before an update",
};

/** BackupItem is one backup on the Hub's disk, from which an App can be restored. */
function BackupItem({
  backup: b,
  names,
  feedback,
  done,
}: {
  backup: Backup;
  names: Map<string, string>;
  feedback: Feedback;
  done: Done;
}) {
  const [app, setApp] = React.useState(b.apps[0] ?? "");
  const [omitted, setOmitted] = React.useState<Omission[]>([]);
  const pickId = React.useId();
  const name = names.get(app) ?? app;
  return (
    <li className="flex flex-col gap-3 px-4 py-3">
      <div>
        <p className="font-semibold">{when(b.takenAt)}</p>
        <p className="text-sm text-muted-foreground">
          {backupKinds[b.kind] ?? b.kind} · {b.apps.length} App{b.apps.length === 1 ? "" : "s"} ·{" "}
          <span className="font-mono">{b.id.slice(0, 8)}</span>
        </p>
      </div>
      {b.apps.length > 0 && (
        <div className="flex flex-col gap-2 sm:flex-row sm:items-start">
          <label htmlFor={pickId} className="sr-only">
            App to restore from the backup of {when(b.takenAt)}
          </label>
          <Select id={pickId} value={app} onChange={(e) => {
              setApp(e.target.value);
              setOmitted([]);
            }} className="sm:max-w-64 sm:flex-1">
            {b.apps.map((id) => (
              <option key={id} value={id}>
                {names.get(id) ?? id}
              </option>
            ))}
          </Select>
          <ConfirmButton
            variant="outline"
            title={`Restore ${name}?`}
            question={
              omitted.length > 0
                ? `${omittedText(omitted)} Everything else will be replaced by the backup of ${when(b.takenAt)}.`
                : `Its App Data now will be replaced by the backup of ${when(b.takenAt)}.`
            }
            confirmLabel={omitted.length > 0 ? "Restore the rest" : `Restore ${name}`}
            pendingLabel="Restoring…"
            confirm={async () => {
              try {
                await api.restoreApp(b.id, app, omitted.length > 0);
              } catch (err) {
                const left = omittedBy(err);
                if (!left) throw err;
                setOmitted(left);
                return false;
              }
              await done(b.id, `${name} was restored to the backup of ${when(b.takenAt)}.`);
            }}
          >
            Restore this App<span className="sr-only"> from the backup of {when(b.takenAt)}</span>
          </ConfirmButton>
        </div>
      )}
      <Said at={b.id} feedback={feedback} />
    </li>
  );
}
