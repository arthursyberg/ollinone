import { ShieldAlert } from "lucide-react";
import * as React from "react";
import { Link, Navigate, NavLink, Outlet, useLocation } from "react-router";

import { useAlerts } from "@/alerts";
import { api, type AppStatus } from "@/api";
import { Ago } from "@/components/ago";
import { Loading } from "@/components/flow-screen";
import { useFix, useProblems } from "@/components/problem-card";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { useHubApps } from "@/hub-apps";
import { useAnnounced } from "@/lib/announce";
import { appTone, type Fix } from "@/lib/attention";
import { backupGlance } from "@/lib/backup-status";
import { areaOf, sections } from "@/lib/sections";
import { useAction } from "@/lib/use-action";
import { type Loaded, useLoad } from "@/lib/use-load";
import { useScreenTitle } from "@/lib/use-screen-title";
import { cn } from "@/lib/utils";
import { useUser } from "@/session";

/**
 * SettingsLayout holds every Admin screen: the Shop, People and System. An
 * area of several screens has a row of them at its top. On a phone System's
 * overview is that list, so its row shows from tablet width up.
 */
export function SettingsLayout() {
  const user = useUser();
  const { pathname } = useLocation();
  const area = areaOf(pathname);
  const within = sections.filter((s) => s.area === area);
  if (user.role !== "admin") return <Navigate to="/" replace />;
  // The overview is a phone's way to System's other screens, so each leads back to it.
  const back = area === "system" && /^\/settings\/[^/]+\/?$/.test(pathname);
  return (
    <div className="mx-auto flex w-full max-w-6xl flex-col gap-6 px-5 pt-3 pb-12">
      {user.secondFactor && within.length > 1 && (
        <nav aria-label={area === "people" ? "People" : "System"} className={cn(area === "system" && "hidden md:block")}>
          <ul className="flex flex-wrap gap-1">
            {within.map((s) => (
              <li key={s.to}>
                <NavLink
                  to={s.to}
                  end={s.to === "/settings"}
                  className={({ isActive }) =>
                    cn(
                      "flex min-h-11 items-center rounded-full px-4 text-[15px] font-medium",
                      isActive ? "bg-secondary-hover font-semibold" : "text-muted-foreground hover:bg-secondary",
                    )
                  }
                >
                  {s.label}
                </NavLink>
              </li>
            ))}
          </ul>
        </nav>
      )}
      {back && (
        <Link to="/settings" className="-mb-4 inline-flex min-h-11 items-center self-start rounded-full pr-3 text-[15px] font-semibold hover:underline md:hidden">
          ‹ System
        </Link>
      )}
      <div className={cn("w-full min-w-0", area !== "shop" && pathname.replace(/\/$/, "") !== "/settings" && "max-w-4xl")}>
        <React.Suspense fallback={<Loading />}>{user.secondFactor ? <Outlet /> : <SecondFactorNeeded />}</React.Suspense>
      </div>
    </div>
  );
}

const areaTitle = "font-display text-3xl leading-[1.08] font-extrabold tracking-tight text-balance outline-none sm:text-[42px]";

/** SettingsOverview is System at a glance: how each part of the Hub is doing, and what to do about it. */
export function SettingsOverview() {
  const problems = useProblems();
  const { reload } = useHubApps();
  React.useEffect(() => void reload(), [reload]);
  const count = problems?.length ?? 0;
  const title = count === 0 ? "Your Hub is up" : `Your Hub is up. ${count === 1 ? "One thing needs" : `${count} things need`} you.`;
  const heading = useScreenTitle("System");
  return (
    <div className="flex flex-col gap-7">
      <h1 ref={heading} tabIndex={-1} className={areaTitle}>
        {title}
      </h1>
      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
        <AppsTile />
        <BackupsTile />
        <UpdatesTile />
        <TunnelTile />
        <RecoveryKitTile />
        <SshTile />
      </div>
    </div>
  );
}

type TileTone = "ok" | "bad" | "new";

/** Tile is one part of the Hub: its state in a sentence, a fix or next step if it needs one, and its screen. */
function Tile({
  title,
  to,
  tone = "ok",
  children,
  fix,
  next,
}: {
  title: string;
  to?: string;
  tone?: TileTone;
  children: React.ReactNode;
  fix?: { label: string; pending: string; does: Fix };
  next?: { to: string; label: string };
}) {
  const run = useFix();
  const { reload } = useAlerts();
  const [said, setSaid] = React.useState("");
  const action = useAction(async (f: Fix) => {
    setSaid("");
    setSaid(await run(f));
    await reload();
  });
  const text = useAnnounced<HTMLParagraphElement>();
  const main = tone === "bad" ? "onAttention" : tone === "new" ? "onPrimary" : "secondary";
  return (
    <Card
      className={cn(
        "flex flex-col sm:min-h-52 gap-2 p-6",
        tone === "bad" && "bg-attention text-attention-foreground",
        tone === "new" && "bg-primary text-primary-foreground",
      )}
    >
      <h2 className="font-display text-2xl font-extrabold tracking-tight">{title}</h2>
      <div className="flex-1 leading-normal">{children}</div>
      {(said || action.error) && (
        <p ref={text} className="text-[15px] leading-snug font-semibold">
          {action.error || said}
        </p>
      )}
      <div className="mt-2 flex flex-wrap items-center gap-2">
        {fix && (
          <Button variant={main} disabled={action.pending} onClick={() => void action.run(fix.does)}>
            {action.pending ? fix.pending : fix.label}
          </Button>
        )}
        {next && (
          <Button asChild variant={main}>
            <Link to={next.to}>{next.label}</Link>
          </Button>
        )}
        {to && (
          <Link to={to} className="inline-flex min-h-11 items-center rounded-full px-3 text-[15px] font-semibold underline-offset-4 hover:underline first:-ml-3">
            Details<span className="sr-only">: {title}</span>
          </Link>
        )}
      </div>
    </Card>
  );
}

/** told is what a tile says of a load: children once it is in. */
function told<T>(value: Loaded<T>, say: (data: T) => React.ReactNode): React.ReactNode {
  if (value.state === "loading") return "Checking…";
  if (value.state === "failed") return `Could not be checked. ${value.message}`;
  return say(value.data);
}

function names(list: AppStatus[]): string {
  const [first, second] = list;
  if (list.length === 1) return first.name;
  if (list.length === 2) return `${first.name} and ${second.name}`;
  return `${first.name}, ${second.name} and ${list.length - 2} more`;
}

function AppsTile() {
  const { all, statuses, checked } = useHubApps();
  const known = [...statuses.values()];
  const bad = known.filter((s) => appTone(s) === "bad");
  const off = known.filter((s) => appTone(s) === "off");
  const good = known.length - bad.length - off.length;
  if (checked && all.length === 0)
    return (
      <Tile title="Apps" next={{ to: "/settings/shop", label: "Browse the Shop" }}>
        No Apps are installed yet.
      </Tile>
    );
  return (
    <Tile
      title="Apps"
      to="/settings/apps"
      tone={bad.length > 0 ? "bad" : "ok"}
      fix={bad.length === 1 ? { label: `Restart ${bad[0].name}`, pending: "Restarting…", does: { do: "restart", appId: bad[0].id } } : undefined}
    >
      {!checked && known.length === 0 ? (
        "Checking…"
      ) : (
        <>
          {good > 0 && <>{good} running. </>}
          {bad.length > 0 && <>{names(bad)} not answering. </>}
          {off.length > 0 && <>{names(off)} stopped. </>}
          {checked && known.length < all.length && <>{all.length - known.length} could not be checked.</>}
        </>
      )}
    </Tile>
  );
}

function BackupsTile() {
  const [data, reload] = useLoad(async () => (await api.destinations()).destinations);
  // A backup taken from here, or a problem gone, changes what there is to say.
  const { alerts } = useAlerts();
  React.useEffect(() => void reload(), [alerts, reload]);
  const list = data.state === "loaded" ? data.data.map((d) => ({ d, glance: backupGlance(d) })) : [];
  const failed = list.filter((x) => x.glance.state === "failed");
  const latest = list.flatMap((x) => (x.d.lastSuccessAt ? [x.d.lastSuccessAt] : [])).sort((a, b) => Date.parse(b) - Date.parse(a))[0];
  return (
    <Tile
      title="Backups"
      to="/settings/backups"
      tone={failed.length > 0 ? "bad" : "ok"}
      fix={data.state === "loaded" ? { label: "Back up now", pending: "Backing up…", does: { do: "back-up" } } : undefined}
    >
      {told(data, () => (
        <>
          {latest ? (
            <>
              Last backup <Ago iso={latest} />.{" "}
            </>
          ) : (
            "No backup yet. "
          )}
          {failed.map((x) => (
            <React.Fragment key={x.d.name}>
              Backing up to {x.d.description} failed: {x.d.lastError}.{" "}
            </React.Fragment>
          ))}
          {list.length === 1 && failed.length === 0 && "Only on this machine: add a second place to be safe."}
        </>
      ))}
    </Tile>
  );
}

function UpdatesTile() {
  const [release] = useLoad(() => api.updates());
  const [apps] = useLoad(async () => (await api.appUpdates().catch(() => ({ updates: [] }))).updates);
  const offers = apps.state === "loaded" ? apps.data : [];
  const failed = release.state === "loaded" && !!release.data.checkError;
  return (
    <Tile
      title="Updates"
      to="/settings/updates"
      tone={failed ? "bad" : offers.length > 0 ? "new" : "ok"}
      next={offers.length > 0 ? { to: "/settings/updates", label: offers.length === 1 ? "See what changed" : `See ${offers.length} updates` } : undefined}
    >
      {told(release, (r) => (
        <>
          {r.release ? `OllinOne ${r.release}` : "The Release it was installed with"}, which updates itself.{" "}
          {failed && "The last check for updates failed. "}
          {offers.length === 1 && `${offers[0].name} ${offers[0].version} is ready.`}
          {offers.length > 1 && `${offers.length} Apps have a new version.`}
        </>
      ))}
    </Tile>
  );
}

function TunnelTile() {
  const [data] = useLoad(() => api.tunnel());
  return (
    <Tile title="Tunnel" to="/settings/tunnel" tone={data.state === "loaded" && data.data.domain && !data.data.connected ? "bad" : "ok"}>
      {told(data, (t) => (
        <span className="[overflow-wrap:anywhere]">
          {t.domain ? `hub.${t.domain}, ${t.connected ? "connected to Cloudflare." : "not connected to Cloudflare right now."}` : "Home Network only."}
        </span>
      ))}
    </Tile>
  );
}

function RecoveryKitTile() {
  const [data] = useLoad(() => api.recoveryKit());
  const outdated = data.state === "loaded" && !data.data.backupKeySaved && !!data.data.backupKey;
  return (
    <Tile title="Recovery Kit" tone={outdated ? "bad" : "ok"} next={{ to: "/recovery-kit", label: outdated ? "Add the backup key" : "Make a new one" }}>
      {told(data, () =>
        outdated
          ? "Yours has no backup key yet: without it, nobody can open your backups."
          : "Yours holds the backup key. Keep it on paper, away from this machine.",
      )}
    </Tile>
  );
}

function SshTile() {
  const [data] = useLoad(() => api.repairKey());
  return (
    <Tile title="SSH" to="/settings/ssh">
      {told(data, ({ key, hostManaged }) =>
        hostManaged ? (
          "Managed on the machine itself. OllinOne leaves it alone."
        ) : key ? (
          <span className="[overflow-wrap:anywhere]">
            One Repair Key may log in from home: {key.type}
            {key.comment && ` ${key.comment}`}.
          </span>
        ) : (
          "No Repair Key, so nobody can log in to the machine."
        ),
      )}
    </Tile>
  );
}

function SecondFactorNeeded() {
  const heading = useScreenTitle("System");
  return (
    <Card className="flex max-w-xl flex-col items-start gap-3 p-7">
      <ShieldAlert className="size-9" aria-hidden="true" />
      <h1 ref={heading} tabIndex={-1} className="font-display text-2xl font-extrabold tracking-tight outline-none">
        Turn on two-factor sign-in first
      </h1>
      <p className="text-muted-foreground">Admins must use two-factor sign-in to manage the Hub. Turn it on, then come back.</p>
      <Button asChild>
        <Link to="/security">Turn on two-factor sign-in</Link>
      </Button>
    </Card>
  );
}
