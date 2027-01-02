import { CheckCircle2, Globe, History, House, KeyRound, LinkIcon, PartyPopper, Route, ShieldCheck, UserPlus, Waypoints } from "lucide-react";
import * as React from "react";
import { Link, Navigate, useSearchParams } from "react-router";

import { api, ApiError, type DestinationKind, type Omission, omittedBy, type SetupDone, type SetupStarted, type SetupStatus } from "@/api";
import { BucketFields, ExternalFields, externalKinds, Field } from "@/components/destination-fields";
import { FlowScreen, Loading } from "@/components/flow-screen";
import { FormFooter } from "@/components/form-footer";
import { NewPasswordFields, newPassword } from "@/components/new-password";
import { OneTimeLink } from "@/components/one-time-link";
import { RecoveryKitSheet } from "@/components/recovery-kit-sheet";
import { RepairKeyField } from "@/components/repair-key-field";
import {
  CloudflareCosts,
  ConnectorLogs,
  connectorLogs,
  DomainField,
  openLink,
  RouteList,
  TokenGuide,
  TunnelTokenField,
} from "@/components/tunnel-parts";
import { TrustCore } from "@/components/trust-core";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select } from "@/components/ui/select";
import { Working } from "@/components/working";
import { omittedText } from "@/lib/retention";
import { setupScreen } from "@/lib/setup-screen";
import { tidyDomain } from "@/lib/tunnel-change";
import { useAction } from "@/lib/use-action";
import { useWatch } from "@/lib/use-watch";
import { errorText, useSession } from "@/session";

// How often setup asks whether the browser arrived, or a restore ended.
const watchEvery = 2000;

const steps = ["Connect", "Your domain", "Routes", "Logins", "Recovery Kit", "Repairs"] as const;

/** stepOf is what FlowScreen shows of where a step is in setup. */
function stepOf(name: (typeof steps)[number]) {
  const step = steps.indexOf(name) + 1;
  return { progress: { step, of: steps.length }, kicker: `Step ${step} · ${name}` };
}

type Answer =
  | { state: "loading" }
  | { state: "failed"; title: string; message: string; retry?: () => void }
  | { state: "loaded"; status: SetupStatus };

/** Setup always stays on local HTTPS after device enrollment. */
export function SetupPage() {
  const { session, signedIn } = useSession();
  const [params, setParams] = useSearchParams();
  const token = params.get("token");
  const [answer, setAnswer] = React.useState<Answer>({ state: "loading" });
  // What only this visit knows: the keys shown once, or that setup is over.
  const [started, setStarted] = React.useState<SetupStarted | null>(null);
  const [done, setDone] = React.useState<SetupDone | null>(null);
  const [finished, setFinished] = React.useState(false);

  const load = React.useCallback(async () => {
    setAnswer({ state: "loading" });
    try {
      setAnswer({ state: "loaded", status: await api.setupStatus() });
    } catch (err) {
      setAnswer({ state: "failed", title: "Your Hub did not answer", message: errorText(err), retry: () => void load() });
    }
  }, []);

  const arrive = React.useCallback(
    async (token: string) => {
      setAnswer({ state: "loading" });
      try {
        setAnswer({ state: "loaded", status: await api.claimSetup(token) });
      } catch (err) {
        if (!(err instanceof ApiError && err.fromHub))
          return setAnswer({
            state: "failed",
            title: "Your Hub did not answer",
            message: errorText(err),
            retry: () => void arrive(token),
          });
        // A link opened twice in the browser that used it goes on.
        const status = await api.setupStatus().catch(() => null);
        if (status && (status.claimed || !status.open)) setAnswer({ state: "loaded", status });
        else setAnswer({ state: "failed", title: "This link no longer works", message: errorText(err) });
      }
      // The link is used up: keep it out of the address and the history.
      setParams({}, { replace: true });
    },
    [setParams],
  );

  // The link works once, even when React runs the effect twice.
  const begun = React.useRef(false);
  React.useEffect(() => {
    if (begun.current) return;
    begun.current = true;
    void (token ? arrive(token) : load());
  }, [token, arrive, load]);

  if (finished) {
    if (answer.state === "loaded" && answer.status.hubUrl && !answer.status.local) {
      return <FlowScreen icon={CheckCircle2} title="Setup complete" kicker="Tunnel only" lede="Sign in as Admin at your public Hub address: the button below opens it with a link that works once. You can now remove the local root from this device.">
        {done && <PersonalLink link={done.personalLink} />}
        <Button asChild size="lg" className="mt-6"><a href={done?.adminLink?.url ?? answer.status.hubUrl}>Open your Hub</a></Button>
      </FlowScreen>;
    }
    return <FinishedStep done={done} />;
  }
  if (started)
    return (
      <RecoveryKitStep
        started={started}
        onDone={async (done) => {
          const status = await api.setupStatus().catch(() => null);
          signedIn(done.user);
          setDone(done);
          setStarted(null);
          if (status?.sshKeyStep) setAnswer({ state: "loaded", status });
          else setFinished(true);
        }}
      />
    );
  if (answer.state === "loading" || session.state === "loading") return <Loading />;
  if (answer.state === "failed")
    return (
      <FlowScreen icon={LinkIcon} kicker="First-run setup" title={answer.title}>
        <Alert variant="destructive">{answer.message}</Alert>
        {answer.retry && (
          <Button size="lg" className="mt-auto w-full" onClick={answer.retry}>
            Try again
          </Button>
        )}
      </FlowScreen>
    );

  const { status } = answer;
  const next = (status: SetupStatus) => setAnswer({ state: "loaded", status });
  if (location.pathname === "/trust" && status.door === "core" && status.localUrl) return <TrustGuide status={status} />;
  const screen = setupScreen(status, session.state === "signed-in");
  switch (screen) {
    case "not-home":
      return (
        <FlowScreen
          icon={House}
          kicker="First-run setup"
          title="Set your Hub up from home"
          lede="This Hub has not been set up yet. For safety, setup is only open to the home network the Hub is on: connect this device to it, then reload this page."
        />
      );
    case "token":
    case "domain":
    case "routes":
      return <TunnelSteps furthest={screen} status={status} next={next} />;
    case "reachable":
      return <ReachableStep />;
    case "trust":
      return <TrustGuide status={status} />;
    case "admin":
      return <AdminStep status={status} onStarted={setStarted} next={next} />;
    case "restoring":
      return <Restoring next={next} />;
    case "ssh":
      return <RepairKeyStep onDone={() => setFinished(true)} />;
    case "sign-in":
      return <Navigate to="/sign-in" replace />;
    case "home":
      return <Navigate to="/" replace />;
  }
}

async function setupLink(): Promise<string> {
  return (await api.setupLink()).url;
}

function TrustGuide({ status }: { status: SetupStatus }) {
  // Once setup is done, a Hub with a domain is at the same addresses at home.
  const moved = !status.open && status.hubUrl && status.domain;
  const hubUrl = moved ? status.hubUrl! : status.localUrl!;
  const apps = moved ? status.domain : status.appDomain;
  return (
    <TrustCore
      hubUrl={hubUrl}
      apps={apps}
      path={status.open ? "/setup" : "/"}
      kicker="Home Network"
      lede="Use local HTTPS for the Hub and its Apps. Setup and restore are available from your Home Network."
    />
  );
}

function ReachableStep() {
  const open = useAction(async () => void (await openLink(setupLink)));
  return (
    <FlowScreen
      icon={CheckCircle2}
      {...stepOf("Routes")}
      title="Continue setup"
      lede="Open a new one-time link here on the Home Network to continue."
    >
      <div className="mt-auto flex flex-col gap-2">
        {open.error && <Alert variant="destructive">{open.error}</Alert>}
        <Button variant="secondary" size="lg" className="w-full" disabled={open.pending} onClick={() => void open.run()}>
          Open it again
        </Button>
      </div>
    </FlowScreen>
  );
}

type TunnelStep = "token" | "domain" | "routes";

/** TunnelSteps are the steps at the Core's own address; until the Tunnel is verified, the Admin may go back. */
function TunnelSteps({
  furthest,
  status,
  next,
}: {
  furthest: TunnelStep;
  status: SetupStatus;
  next: (status: SetupStatus) => void;
}) {
  // The step gone back to, if any: the Hub knows only the furthest.
  const [back, setBack] = React.useState<TunnelStep | null>(null);
  const saved = (status: SetupStatus) => {
    setBack(null);
    next(status);
  };
  switch (back ?? furthest) {
    case "token":
      return <TokenStep status={status} replacing={furthest !== "token"} onSaved={saved} onKeep={() => setBack(null)} />;
    case "domain":
      return <DomainStep status={status} onSaved={saved} onBack={() => setBack("token")} />;
    case "routes":
      return <RoutesStep status={status} next={next} onBack={() => setBack("domain")} />;
  }
}

function TokenStep({
  status,
  replacing,
  onSaved,
  onKeep,
}: {
  status: SetupStatus;
  /** Whether a token is connected already, which this one would replace. */
  replacing: boolean;
  onSaved: (status: SetupStatus) => void;
  onKeep: () => void;
}) {
  const local = useAction(async () => onSaved(await api.setupLocal()));
  const [both, setBoth] = React.useState(status.local ?? false);
  const [logs, setLogs] = React.useState<string[]>([]);
  const connect = useAction(async (token: string) => {
    setLogs([]);
    try {
      onSaved(await api.setupTunnel(token, both));
    } catch (err) {
      setLogs(connectorLogs(err));
      throw err;
    }
  });
  return (
    <FlowScreen
      icon={Waypoints}
      {...stepOf("Connect")}
      title="Choose how to connect"
      lede="Local access works without internet or a public domain. Use a password and an authenticator app during setup."
    >
      <form
        className="flex flex-1 flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          void connect.run(String(new FormData(e.currentTarget).get("token")));
        }}
      >
        {!replacing && <>
          <Button type="button" size="lg" disabled={connect.pending || local.pending} onClick={() => void local.run()}>Use Home Network only</Button>
          {local.error && <Alert variant="destructive">{local.error}</Alert>}
        </>}
        <h2 className="font-display text-xl font-bold">Connect your Tunnel</h2>
        <p>For remote access, use a Cloudflare account and your own domain. No DNS API key is needed.</p>
        <label className="flex gap-2"><input type="checkbox" checked={both} onChange={e => setBoth(e.target.checked)} />Also keep Local access</label>
        <TunnelTokenField required readOnly={connect.pending} />
        <TokenGuide />
        <CloudflareCosts />
        {connect.pending && <Working>Starting the Tunnel and waiting for Cloudflare. This can take half a minute.</Working>}
        <ConnectorLogs lines={logs} />
        <FormFooter error={connect.error} pending={connect.pending} label="Connect" pendingLabel="Connecting…">
          {replacing && (
            <Button type="button" variant="ghost" size="lg" className="w-full" disabled={connect.pending} onClick={onKeep}>
              Keep the connected tunnel
            </Button>
          )}
        </FormFooter>
      </form>
    </FlowScreen>
  );
}

function DomainStep({
  status,
  onSaved,
  onBack,
}: {
  status: SetupStatus;
  onSaved: (status: SetupStatus) => void;
  onBack: () => void;
}) {
  const [domain, setDomain] = React.useState(status.domain ?? "");
  const save = useAction(async () => onSaved(await api.setupDomain(domain)));
  const tidy = tidyDomain(domain);
  return (
    <FlowScreen
      icon={Globe}
      {...stepOf("Your domain")}
      title="What is your domain?"
      lede={`${status.connected ? "Your Tunnel is connected to Cloudflare. " : ""}Now type the domain you added there: your Hub and every App get a name under it.`}
      onBack={save.pending ? undefined : onBack}
    >
      <form
        className="flex flex-1 flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          void save.run();
        }}
      >
        <DomainField
          label="Domain"
          placeholder="example.com"
          required
          autoFocus
          value={domain}
          onChange={(e) => setDomain(e.target.value)}
        />
        <ul aria-label="Names under your domain" className="flex flex-wrap gap-2">
          {["hub", "notes", "photos"].map((name) => (
            <li key={name} className="max-w-full rounded-full bg-secondary px-3.5 py-2 text-sm [overflow-wrap:anywhere]">
              {name}.{tidy || "example.com"}
            </li>
          ))}
        </ul>
        <NotConnected status={status} />
        <FormFooter error={save.error} pending={save.pending} label="Continue" pendingLabel="Saving…" />
      </form>
    </FlowScreen>
  );
}

function RoutesStep({
  status,
  next,
  onBack,
}: {
  status: SetupStatus;
  next: (status: SetupStatus) => void;
  onBack: () => void;
}) {
  const proceed = useAction(async () => { window.location.assign(await setupLink()); });
  useWatch(async () => {
    const now = await api.setupStatus();
    if (now.step !== "verify" || now.connected !== status.connected) next(now);
  }, watchEvery);
  return (
    <FlowScreen
      icon={Route}
      {...stepOf("Routes")}
      title="Send your names to the Hub"
      lede="Add these two routes to your tunnel in the Cloudflare dashboard, then check the public Hub from outside your network. Finish setup here."
      onBack={onBack}
    >
      <div className="flex flex-1 flex-col gap-4">
        <RouteList routes={status.routes ?? []} />
        <NotConnected status={status} />
        <div className="mt-auto pt-2">
          <p className="mb-3 [overflow-wrap:anywhere]">Check {status.hubUrl} before continuing. {status.local && "For Local access, point both names at the Core IP in your router’s local DNS with a 30-second TTL."}</p>
          {proceed.error && <Alert variant="destructive">{proceed.error}</Alert>}
          <Button className="w-full" size="lg" disabled={proceed.pending} onClick={() => void proceed.run()}>Continue setup</Button>
        </div>
      </div>
    </FlowScreen>
  );
}

/** NotConnected warns that a tunnel that connected before is not connected now. */
function NotConnected({ status }: { status: SetupStatus }) {
  if (status.connected) return null;
  return (
    <Alert variant="destructive">
      The Tunnel is not connected to Cloudflare right now. Check the Core's internet connection; if the tunnel was deleted,
      go back and paste another token.
    </Alert>
  );
}

function RestoreFailed({ status }: { status: SetupStatus }) {
  if (status.restore?.state !== "failed") return null;
  return (
    <Alert variant="destructive" className="mb-4">
      Restoring from the backup failed: {status.restore.error ?? "unknown error"}
    </Alert>
  );
}

/** AdminStep creates the first Admin, or, for a Hub whose machine died, starts a Hub Restore instead. */
function AdminStep({
  status,
  onStarted,
  next,
}: {
  status: SetupStatus;
  onStarted: (started: SetupStarted) => void;
  next: (status: SetupStatus) => void;
}) {
  // After a failed restore the Admin most likely wants to try it again.
  const [restoring, setRestoring] = React.useState(status.restore?.state === "failed");
  const create = useAction(async (form: HTMLFormElement) => {
    const d = new FormData(form);
    onStarted(await api.startSetup(
      String(d.get("username")).trim(), newPassword(d),
      String(d.get("personalUsername")).trim(), newPassword(d, "personal-"),
    ));
  });
  if (restoring && status.canRestore) return <RestoreStep status={status} next={next} onBack={() => setRestoring(false)} />;
  return (
    <FlowScreen
      icon={UserPlus}
      {...stepOf("Logins")}
      title="Create two logins"
      lede="Use the Admin login to manage the Hub and the personal login to open Apps. Choose different usernames and passwords."
    >
      <form
        className="flex flex-1 flex-col"
        onSubmit={(e) => {
          e.preventDefault();
          void create.run(e.currentTarget);
        }}
      >
        <div className="flex flex-col gap-3">
          <Label htmlFor="username">Admin username</Label>
          <Input id="username" name="username" autoComplete="username" autoCapitalize="none" spellCheck={false} required autoFocus />
          <NewPasswordFields label="Admin password" />
          <Label htmlFor="personalUsername" className="mt-3">Personal username</Label>
          <Input id="personalUsername" name="personalUsername" autoComplete="section-personal username" autoCapitalize="none" spellCheck={false} required />
          <NewPasswordFields label="Personal password" prefix="personal-" />
          <p className="text-sm text-muted-foreground">
            The Admin cannot open personal records through the Hub. Anyone with root access to the host or the backup keys may still read raw data.
          </p>
        </div>
        <FormFooter error={create.error} pending={create.pending} label="Continue" pendingLabel="Creating…">
          {status.canRestore && (
            <Button type="button" variant="ghost" size="lg" className="w-full" onClick={() => setRestoring(true)}>
              Bringing back an old Hub? Restore from a backup
            </Button>
          )}
        </FormFooter>
      </form>
    </FlowScreen>
  );
}

const places: { kind: DestinationKind; label: string }[] = [
  ...externalKinds,
  { kind: "s3", label: "A bucket (S3-compatible, such as Backblaze B2)" },
];

/** RestoreStep starts a Hub Restore: the backup key, and where the backups are. */
function RestoreStep({
  status,
  next,
  onBack,
}: {
  status: SetupStatus;
  next: (status: SetupStatus) => void;
  onBack: () => void;
}) {
  const [kind, setKind] = React.useState<DestinationKind>("drive");
  // What the backup leaves out, once the Hub has looked: the Admin sees it
  // before the restore goes ahead.
  const [omitted, setOmitted] = React.useState<Omission[]>([]);
  const [replaceIngress, setReplaceIngress] = React.useState(false);
  const [review, setReview] = React.useState<{
    request: Record<string, string | boolean>;
    backupTakenAt: string;
    historyAt: string | null;
    users: string[];
  }>();
  const restore = useAction(async (form: HTMLFormElement) => {
    const fields = Object.fromEntries(new FormData(form)) as Record<string, string>;
    const request = review?.request ?? { ...fields, withoutOmitted: omitted.length > 0, replaceIngress };
    try {
      const { backup } = await api.restoreHub(request, review ? fields : undefined);
      next({ ...status, restore: { state: "restoring", backupTakenAt: backup.takenAt, updatedAt: new Date().toISOString() } });
    } catch (err) {
      const left = omittedBy(err);
      if (left) {
        setOmitted(left);
        return;
      }
      if (!(err instanceof ApiError) || err.code !== "restore_review") throw err;
      const { backup, backupTakenAt, historyAt, users } = err.data;
      setReview({
        request: { ...request, backup: String(backup) },
        backupTakenAt: String(backupTakenAt),
        historyAt: historyAt ? String(historyAt) : null,
        users: users as string[],
      });
    }
  });
  if (review) {
    return (
      <FlowScreen
        icon={History}
        {...stepOf("Logins")}
        title="Review restored Users"
        lede="Deletion history may be incomplete. Check each User before sign-in resumes. Erasing a User removes their private data from the restored Hub."
        onBack={restore.pending ? undefined : () => { setReview(undefined); setOmitted([]); restore.setError(""); }}
      >
        <dl className="mb-5 grid gap-1 text-sm">
          <dt className="font-medium">Backup taken</dt>
          <dd>{new Date(review.backupTakenAt).toLocaleString()}</dd>
          <dt className="mt-2 font-medium">Deletion history synced</dt>
          <dd>{review.historyAt ? new Date(review.historyAt).toLocaleString() : "Unavailable"}</dd>
        </dl>
        <form className="flex flex-1 flex-col gap-4" onSubmit={(e) => {
          e.preventDefault();
          void restore.run(e.currentTarget);
        }}>
          {review.users.length === 0 && <p>No personal accounts remain to review.</p>}
          {review.users.map((name, index) => (
            <div key={name} className="grid gap-2">
              <Label htmlFor={`decision-${index}`}>{name}</Label>
              <Select id={`decision-${index}`} name={name} defaultValue="" required>
                <option value="" disabled>Choose an action</option>
                <option value="keep">Keep this User</option>
                <option value="erase">Erase this User</option>
              </Select>
            </div>
          ))}
          <FormFooter error={restore.error} pending={restore.pending} label="Confirm and restore" pendingLabel="Checking review…" />
        </form>
      </FlowScreen>
    );
  }
  return (
    <FlowScreen
      icon={History}
      {...stepOf("Logins")}
      title="Restore from a backup"
      lede={
        <>
          Bring back a Hub whose machine died: its Users, settings, Apps, their data and saved access settings.
        </>
      }
      onBack={restore.pending ? undefined : onBack}
    >
      <RestoreFailed status={status} />
      <form
        className="flex flex-1 flex-col"
        // Another place may hold another backup: look again.
        onChange={() => setOmitted([])}
        onSubmit={(e) => {
          e.preventDefault();
          void restore.run(e.currentTarget);
        }}
      >
        <div className="flex flex-col gap-4">
          <Field label="Backup encryption key" name="backupKey" hint="As your Recovery Kit shows it." />
          <div className="flex flex-col gap-2">
            <Label htmlFor="kind">Where are the backups?</Label>
            <Select id="kind" name="kind" value={kind} onChange={(e) => setKind(e.target.value as DestinationKind)}>
              {places.map((p) => (
                <option key={p.kind} value={p.kind}>
                  {p.label}
                </option>
              ))}
            </Select>
          </div>
          {kind === "s3" ? <BucketFields /> : <ExternalFields kind={kind} filesystems={status.filesystems ?? []} />}
          <label className="flex items-start gap-2.5 text-sm">
            <input
              type="checkbox"
              className="mt-0.5 size-4 rounded border-input accent-primary"
              checked={replaceIngress}
              onChange={(e) => setReplaceIngress(e.target.checked)}
            />
            <span>Replace the backup’s saved access settings with the ones you just set up on this Core</span>
          </label>
        </div>
        {omitted.length > 0 && <Alert className="mt-4">{omittedText(omitted, (app) => app)}</Alert>}
        <FormFooter error={restore.error} pending={restore.pending} label={omitted.length > 0 ? "Restore the rest" : "Restore this Hub"} pendingLabel="Looking for the backups…" />
      </form>
    </FlowScreen>
  );
}

/** Restoring follows a Hub Restore until it ends; the Hub restarts for it. */
function Restoring({ next }: { next: (status: SetupStatus) => void }) {
  useWatch(async () => {
    const now = await api.setupStatus();
    if (now.restore?.state === "restoring") return;
    if (now.open) return next(now);
    // A fresh start: the session and everything else this page knew is gone.
    location.assign(now.restore?.problems?.length ? "/sign-in?restored=partly" : "/sign-in?restored=1");
  }, watchEvery);
  return (
    <FlowScreen
      icon={History}
      kicker="Hub Restore"
      title="Bringing your Hub back"
      lede="The Hub restarts, puts back its own state, then brings back each App with its data."
    >
      <Working>Restoring. This can take a while: keep this page open, and it moves on by itself.</Working>
    </FlowScreen>
  );
}

function RecoveryKitStep({
  started,
  onDone,
}: {
  started: SetupStarted;
  onDone: (done: SetupDone) => Promise<void>;
}) {
  const finish = useAction(async (typed: string) => {
    await onDone(await api.completeSetup(started.setupToken, typed));
  });
  return (
    <FlowScreen
      icon={ShieldCheck}
      {...stepOf("Recovery Kit")}
      title="Save your Recovery Kit"
      lede="These are your emergency keys. Print them and keep the page outside the Hub: the recovery code is shown only now."
    >
      <RecoveryKitSheet kit={started.recoveryKit} />
      <form
        className="mt-6 flex flex-1 flex-col print:hidden"
        onSubmit={(e) => {
          e.preventDefault();
          void finish.run(String(new FormData(e.currentTarget).get("recoveryCode")));
        }}
      >
        <div className="flex flex-col gap-3">
          <Label htmlFor="recoveryCode" className="leading-snug">
            Type the recovery code back to confirm you saved it
          </Label>
          <Input
            id="recoveryCode"
            name="recoveryCode"
            autoComplete="off"
            autoCapitalize="characters"
            spellCheck={false}
            required
            className="font-mono"
          />
        </div>
        <FormFooter error={finish.error} pending={finish.pending} label="I saved it" pendingLabel="Checking…" />
      </form>
    </FlowScreen>
  );
}

/** RepairKeyStep is setup's optional last step: the Repair Key. */
function RepairKeyStep({ onDone }: { onDone: () => void }) {
  const save = useAction(async (key: string) => {
    await api.setupRepairKey(key);
    onDone();
  });
  const skip = useAction(async () => {
    try {
      await api.skipRepairKey();
    } catch (err) {
      // The step is over already, so there is nothing left to skip.
      if (!(err instanceof ApiError && err.code === "ssh_key_step_taken")) throw err;
    }
    onDone();
  });
  const pending = save.pending || skip.pending;
  return (
    <FlowScreen
      icon={KeyRound}
      {...stepOf("Repairs")}
      title="Add a Repair Key?"
      lede="The Repair Key lets you log in to the machine over SSH, from your home network, if something ever breaks. Without one, nobody can. You can add, change or remove it later in settings."
    >
      <form
        className="flex flex-1 flex-col"
        onSubmit={(e) => {
          e.preventDefault();
          void save.run(String(new FormData(e.currentTarget).get("key")));
        }}
      >
        <RepairKeyField />
        <FormFooter error={save.error || skip.error} pending={pending} label="Add this key" pendingLabel="Saving…">
          <Button type="button" variant="ghost" size="lg" className="w-full" disabled={pending} onClick={() => void skip.run()}>
            Skip
          </Button>
        </FormFooter>
      </form>
    </FlowScreen>
  );
}

/** PersonalLink is how the personal User signs in the first time, on a device of their own. */
function PersonalLink({ link }: { link: SetupDone["personalLink"] }) {
  const [hidden, setHidden] = React.useState(false);
  if (hidden) return null;
  return <OneTimeLink title="Sign-in link for your personal login" link={link} onDismiss={() => setHidden(true)} />;
}

function FinishedStep({ done }: { done: SetupDone | null }) {
  return (
    <FlowScreen
      icon={PartyPopper}
      kicker="All set"
      title="Your Hub is ready"
      lede={
        <>
          On your Home Network, open <strong className="text-foreground [overflow-wrap:anywhere]">{location.origin}</strong>. Next, set up a Passkey or an authenticator app for the Admin: a password alone cannot sign you in.
        </>
      }
    >
      {done && <PersonalLink link={done.personalLink} />}
      <p className="mt-3 text-sm text-muted-foreground">
        Open that link with your personal username and password. You can make a new one in Users at any time.
      </p>
      <div className="mt-auto flex flex-col gap-2 pt-6">
        <Button asChild size="lg" className="w-full">
          <Link to="/security" replace>
            Protect the Admin sign-in
          </Link>
        </Button>
      </div>
    </FlowScreen>
  );
}
