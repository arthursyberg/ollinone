import { CheckCircle2, House, Route, Wrench } from "lucide-react";
import * as React from "react";
import { useSearchParams } from "react-router";

import { api, ApiError, type LocalRepaired, type TunnelChange, type TunnelRepairStatus } from "@/api";
import { FlowScreen, Loading } from "@/components/flow-screen";
import { FormFooter } from "@/components/form-footer";
import { ConnectorLogs, connectorLogs, ContinueAtHub, DomainField, RouteList, TokenGuide, TunnelTokenField } from "@/components/tunnel-parts";
import { TrustCore } from "@/components/trust-core";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Working } from "@/components/working";
import { useAction } from "@/lib/use-action";
import { useLoad } from "@/lib/use-load";
import { useWatch } from "@/lib/use-watch";
import { FinishTunnelChange } from "@/routes/tunnel-change";

/**
 * TunnelRepairPage is Tunnel Repair. At the Core's own address, over plain
 * HTTP, it only leads to local HTTPS. There it takes the recovery code and a
 * new tunnel token, then shows the routes to add and
 * the link that proves them; through the Tunnel, with the link's token, it
 * finishes the repair.
 */
export function TunnelRepairPage() {
  const [params] = useSearchParams();
  const token = params.get("token");
  return token ? (
    <FinishTunnelChange
      token={token}
      icon={Wrench}
      kicker="Tunnel Repair"
      failed="The repair did not finish"
      title="Your Hub is back"
      lede="The new tunnel is saved, and your Hub is reachable again. If it moved to a new domain, everyone signs in again."
    />
  ) : (
    <StartRepair />
  );
}

// How often the page asks how the Tunnel is: it closes once it is back.
const watchEvery = 4000;

/**
 * repairStatus is how Tunnel Repair stands. It is only on the Home Network,
 * never through the Tunnel: a browser told so came through the Tunnel, which then works.
 */
async function repairStatus(): Promise<TunnelRepairStatus> {
  try {
    return await api.tunnelRepair();
  } catch (err) {
    if (err instanceof ApiError && err.code === "not_at_core_address") return { open: false, hubUrl: location.origin };
    throw err;
  }
}

function StartRepair() {
  const [first, reload] = useLoad(repairStatus);
  // The newest answer the watch got; one it misses changes nothing here.
  const [latest, setLatest] = React.useState<TunnelRepairStatus | null>(null);
  const [change, setChange] = React.useState<TunnelChange | null>(null);
  const [atHome, setAtHome] = React.useState(false);
  const [gaveUp, setGaveUp] = React.useState(false);
  const [logs, setLogs] = React.useState<string[]>([]);

  // A check that began before the repair did must not call it over.
  const changeRef = React.useRef(change);
  changeRef.current = change;
  useWatch(async () => {
    const before = changeRef.current;
    const now = await repairStatus();
    if (before !== changeRef.current) return;
    // The Hub gave the change up: back to the form, which says so.
    if (before && now.open && !now.change) {
      setChange(null);
      setGaveUp(true);
    }
    setLatest(now);
  }, watchEvery);

  const repair = useAction(async (d: FormData) => {
    setLogs([]);
    setGaveUp(false);
    try {
      const { change } = await api.repairTunnel(
        String(d.get("recoveryCode")).trim(),
        String(d.get("token")).trim(),
        String(d.get("domain")).trim(),
      );
      setChange(change);
    } catch (err) {
      setLogs(connectorLogs(err));
      throw err;
    }
  });

  const status = latest ?? (first.state === "loaded" ? first.data : null);
  if (!status && first.state === "failed")
    return (
      <FlowScreen icon={Wrench} kicker="Tunnel Repair" title="Not available here">
        <Alert variant="destructive">{first.message}</Alert>
        <Button size="lg" className="mt-auto w-full" onClick={() => void reload()}>
          Try again
        </Button>
      </FlowScreen>
    );
  if (!status) return <Loading />;
  const { open, local, door, localUrl, domain, hubUrl, change: waiting } = status;

  // Before the rest, so a Tunnel that comes back does not hide what to do at home.
  if (atHome) return <RepairLocal onBack={() => setAtHome(false)} />;

  if (!open) {
    return (
      <FlowScreen
        icon={CheckCircle2}
        kicker="Tunnel Repair"
        title={change ? "Your Hub is back" : "Your Hub is reachable"}
        lede={
          change
            ? "The new tunnel is saved, and this page is closed until it is needed again."
            : "The Tunnel is connected, so there is nothing to repair here."
        }
      >
        {hubUrl && (
          <Button asChild size="lg" className="mt-auto w-full">
            <a href={hubUrl}>Open your Hub</a>
          </Button>
        )}
      </FlowScreen>
    );
  }

  if (door === "core" && localUrl) {
    return (
      <TrustCore
        hubUrl={localUrl}
        path="/tunnel-repair"
        kicker="Repair at home"
        lede="The Tunnel has been down for a while. To repair how your Hub is reached, you need the recovery code from your Recovery Kit. It can reset the Admin, so type it only over HTTPS. If this device already trusts this Core, continue now."
      />
    );
  }

  if (change) {
    return (
      <FlowScreen
        icon={Route}
        kicker="Tunnel Repair · Step 2"
        title="Add the routes"
        lede={
          <>
            The new tunnel is connected. Give it these two routes in the Cloudflare dashboard, then continue: your browser
            opens the Hub at its own address, which proves they work. Nothing is saved until it does.
          </>
        }
      >
        <div className="flex flex-1 flex-col gap-4">
          <RouteList routes={change.routes} />
          <div className="mt-auto flex flex-col gap-2 pt-2">
            <ContinueAtHub hubUrl={change.hubUrl} link={() => Promise.resolve(change.url ?? change.hubUrl)} />
            <Button type="button" variant="ghost" size="lg" className="w-full" onClick={() => setChange(null)}>
              Start over
            </Button>
          </div>
        </div>
      </FlowScreen>
    );
  }

  return (
    <FlowScreen
      icon={Wrench}
      kicker="Tunnel Repair · Step 1"
      title="Repair your Tunnel"
      lede="The Tunnel has been down for a while, so nobody can reach your Hub from away. Give it a new tunnel, with the recovery code from your Recovery Kit."
    >
      <form
        className="flex flex-1 flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          void repair.run(new FormData(e.currentTarget));
        }}
      >
        {gaveUp ? (
          <Alert variant="destructive">
            No browser reached the Hub through the new tunnel in time, so nothing was saved. Check its routes, then start again.
          </Alert>
        ) : (
          waiting && (
            <Alert>
              A repair is waiting for its link, which only the page that started it has. Starting again here takes its place.
            </Alert>
          )
        )}
        <RecoveryCodeField />
        <TunnelTokenField label="New install command or tunnel token" required />
        <TokenGuide />
        <div className="flex flex-col gap-2">
          <DomainField label={`New domain (leave empty to keep ${domain ?? "the current one"})`} />
          <p className="text-sm text-muted-foreground">
            On a new domain every App restarts and every User signs in again.
          </p>
        </div>
        {repair.pending && <Working>Starting the new tunnel and waiting for Cloudflare. This can take half a minute.</Working>}
        <ConnectorLogs lines={logs} />
        <FormFooter error={repair.error} pending={repair.pending} label="Connect the new tunnel" pendingLabel="Connecting…">
          {local && hubUrl ? (
            <p className="text-center text-sm text-muted-foreground">
              Home Network access is on: at home, <a className="underline" href={hubUrl}>open your Hub</a>.
            </p>
          ) : (
            <Button type="button" variant="secondary" size="lg" className="w-full" disabled={repair.pending} onClick={() => setAtHome(true)}>
              Use Home Network access
            </Button>
          )}
        </FormFooter>
      </form>
    </FlowScreen>
  );
}

function RecoveryCodeField() {
  return (
    <div className="flex flex-col gap-3">
      <Label htmlFor="recoveryCode">Recovery code</Label>
      <Input
        id="recoveryCode"
        name="recoveryCode"
        autoComplete="off"
        autoCapitalize="characters"
        spellCheck={false}
        required
        autoFocus
        className="font-mono"
      />
    </div>
  );
}

/** RepairLocal turns on Home Network access, for a Hub whose Tunnel cannot be repaired now. */
function RepairLocal({ onBack }: { onBack: () => void }) {
  const [done, setDone] = React.useState<LocalRepaired | null>(null);
  const repair = useAction(async (code: string) => setDone(await api.repairLocal(code)));
  if (done)
    return (
      <FlowScreen
        icon={CheckCircle2}
        kicker="Repair at home"
        title="Home Network access is on"
        lede="Your Hub and its Apps keep their addresses, and everyone stays signed in. Two things are left to do at home."
      >
        <ol className="list-decimal space-y-3 pl-5 text-[15px] [overflow-wrap:anywhere]">
          <li>
            In your router&apos;s local DNS, point {done.hostnames.map((h, i) => (
              <React.Fragment key={h}>
                {i > 0 && " and "}
                <strong>{h}</strong>
              </React.Fragment>
            ))}{" "}
            at the Core, as you did for {location.hostname}.
          </li>
          <li>
            On each other device, open <strong>http://</strong> with the Core&apos;s IP address, then <strong>/trust</strong>. It shows how to
            trust this Core. This device already does.
          </li>
        </ol>
        <Button asChild size="lg" className="mt-auto w-full">
          <a href={done.hubUrl}>Open your Hub</a>
        </Button>
      </FlowScreen>
    );
  return (
    <FlowScreen
      icon={House}
      kicker="Repair at home"
      title="Reach your Hub at home"
      lede="Turn on Home Network access with the recovery code from your Recovery Kit. It needs no internet and no Cloudflare. Your Tunnel stays as it is, and you can repair it later."
    >
      <form
        className="flex flex-1 flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          void repair.run(String(new FormData(e.currentTarget).get("recoveryCode")).trim());
        }}
      >
        <RecoveryCodeField />
        {repair.pending && <Working>Starting Home Network access.</Working>}
        <FormFooter
          error={repair.error}
          pending={repair.pending}
          label="Turn on Home Network access"
          pendingLabel="Turning on…"
          onBack={repair.pending ? undefined : onBack}
        />
      </form>
    </FlowScreen>
  );
}
