import { Plus, RotateCw, ShieldAlert, Smartphone } from "lucide-react";
import * as React from "react";
import { Link } from "react-router";

import { api, type AppStatus, type Device, type InstalledApp } from "@/api";
import { AppIcon } from "@/components/app-icon";
import { ProblemCard, useProblems } from "@/components/problem-card";
import { PromptCard, RecoveryKitPrompt } from "@/components/prompt-card";
import { Ring } from "@/components/ring";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { useHubApps } from "@/hub-apps";
import { appTone, type Tone } from "@/lib/attention";
import { byteSize } from "@/lib/format";
import { withoutPhone } from "@/lib/phones";
import { angleOf, pointOn, ringMax } from "@/lib/ring";
import { useScreenTitle } from "@/lib/use-screen-title";
import { useWatch } from "@/lib/use-watch";
import { cn } from "@/lib/utils";
import { useUser } from "@/session";

function greeting(now = new Date()): string {
  const h = now.getHours();
  if (h < 5 || h >= 18) return "Good evening";
  if (h < 12) return "Good morning";
  return "Good afternoon";
}

const stateWords: Record<Tone, string> = { ok: "Running", bad: "Not answering", off: "Stopped", unknown: "" };

/**
 * Launcher is every User's home: the Apps they may open around the ring,
 * each opening at its own address. The Hub lists only those Apps, so
 * Restrictions never show. For an Admin each segment shows how its App is
 * doing, and what needs them stands beside the ring.
 */
export function Launcher() {
  const { mine, statuses, checked, reload } = useHubApps();
  const user = useUser();
  const manages = user.role === "admin" && user.secondFactor;
  React.useEffect(() => void reload(), [reload]);

  // Only an Admin is told how Apps are doing; for anyone else a segment is just an App.
  const toneOf = (a: InstalledApp): Tone => (manages ? appTone(statuses.get(a.id)) : "ok");
  const apps = mine.state === "loaded" ? mine.data : [];
  return (
    <div className="mx-auto flex w-full max-w-6xl flex-1 flex-col gap-8 px-5 pt-4 pb-10 lg:flex-row lg:items-center lg:justify-between lg:gap-16">
      <div className="contents lg:flex lg:w-[34rem] lg:shrink-0 lg:flex-col lg:items-center lg:gap-8">
        <div className="hidden w-full lg:block">
          {mine.state === "loading" && <EmptyRing label="Loading your Apps" />}
          {mine.state === "failed" && <EmptyRing />}
          {mine.state === "loaded" && (apps.length === 0 ? <EmptyRing plus /> : <AppRing apps={apps.slice(0, ringMax)} total={apps.length} toneOf={toneOf} statuses={statuses} checked={!manages || checked} />)}
        </div>
      </div>
      <div className="flex min-w-0 flex-1 flex-col gap-6 lg:max-w-md">
        <Headline apps={apps} toneOf={toneOf} />
        {mine.state === "failed" && (
          <div className="flex flex-col items-start gap-3">
            <Alert variant="destructive">Your Apps could not be loaded. {mine.message}</Alert>
            <Button variant="secondary" onClick={() => void reload()}>
              <RotateCw aria-hidden="true" />
              Try again
            </Button>
          </div>
        )}
        <Needs />
        {mine.state === "loaded" && apps.length === 0 && <NoApps admin={user.role === "admin"} />}
        {mine.state === "loading" && <LoadingGrid />}
        {apps.length > 0 && <AppGrid apps={apps} toneOf={toneOf} className="lg:hidden" />}
        {apps.length > ringMax && (
          <section aria-labelledby="more-apps" className="hidden flex-col gap-3 lg:flex">
            <h2 id="more-apps" className="font-display text-lg font-bold">
              More Apps
            </h2>
            <AppGrid apps={apps.slice(ringMax)} toneOf={toneOf} />
          </section>
        )}
        <PhoneApps apps={apps} />
      </div>
    </div>
  );
}

/** Headline says how things are in one line, beside a small ring where the large one has no room. */
function Headline({ apps, toneOf }: { apps: InstalledApp[]; toneOf: (a: InstalledApp) => Tone }) {
  const user = useUser();
  const problems = useProblems();
  const heading = useScreenTitle("");
  const text =
    problems && problems.length > 0
      ? `${problems.length === 1 ? "One thing needs" : `${problems.length} things need`} you, ${user.username}`
      : `${greeting()}, ${user.username}`;
  const good = apps.filter((a) => toneOf(a) === "ok").length;
  return (
    <div className="flex items-center gap-5">
      {apps.length > 0 && (
        <div className="relative size-28 shrink-0 lg:hidden" aria-hidden="true">
          <Ring tones={apps.map(toneOf)} width={apps.length > 24 ? 4 : 7} />
          <span className="absolute inset-0 flex items-center justify-center font-display text-2xl font-extrabold">
            {good === apps.length ? good : `${good}/${apps.length}`}
          </span>
        </div>
      )}
      <h1
        ref={heading}
        tabIndex={-1}
        className="min-w-0 flex-1 font-display text-3xl leading-[1.08] font-extrabold tracking-tight text-balance outline-none [overflow-wrap:anywhere] lg:text-[46px]"
      >
        {text}
      </h1>
    </div>
  );
}

/**
 * AppRing is the Apps around the ring, each by its own segment. The middle
 * sums them up, and tells about the App pointed at.
 */
function AppRing({
  apps,
  total,
  toneOf,
  statuses,
  checked,
}: {
  apps: InstalledApp[];
  total: number;
  toneOf: (a: InstalledApp) => Tone;
  statuses: ReadonlyMap<string, AppStatus>;
  checked: boolean;
}) {
  const manages = statuses.size > 0;
  const [over, setOver] = React.useState<string | null>(null);
  const app = apps.find((a) => a.id === over);
  const st = app && statuses.get(app.id);
  const good = apps.filter((a) => toneOf(a) === "ok").length;
  const crowded = apps.length > 9;
  const summary: [string, string] = app
    ? [app.name, st ? `${stateWords[appTone(st)]} · ${byteSize(st.dataBytes)}` : "Open it"]
    : manages && checked && good < apps.length
      ? [`${good} of ${apps.length}`, "Apps running"]
      : [String(total), total === 1 ? "App" : "Apps"];
  return (
    <div className="relative mx-auto aspect-square w-full max-w-[34rem]">
      <Ring tones={apps.map(toneOf)} width={2.9} className="absolute inset-0" />
      <ul aria-label="Your Apps">
        {apps.map((a, i) => {
          const at = pointOn(50, crowded ? 36.5 : 34, angleOf(i, apps.length));
          const tone = toneOf(a);
          return (
            <li key={a.id} className="absolute w-26 -translate-x-1/2 -translate-y-1/2" style={{ left: `${at.x}%`, top: `${at.y}%` }}>
              <a
                href={a.url}
                onMouseEnter={() => setOver(a.id)}
                onMouseLeave={() => setOver(null)}
                onFocus={() => setOver(a.id)}
                onBlur={() => setOver(null)}
                className="group flex flex-col items-center gap-1.5 rounded-3xl text-center"
              >
                <AppIcon name={a.name} src={a.icon} tone={tone} className={cn("transition-transform duration-200 group-hover:scale-108", crowded ? "size-15" : "size-18")} />
                <span className="line-clamp-2 text-[15px] leading-tight font-semibold break-words">
                  {a.name}
                  {(tone === "bad" || tone === "off") && <span className="sr-only">, {stateWords[tone].toLowerCase()}</span>}
                </span>
              </a>
            </li>
          );
        })}
      </ul>
      {/* The links say each App's name themselves: this only sums up for the eye. */}
      <div className="pointer-events-none absolute inset-0 m-auto flex h-36 w-44 flex-col items-center justify-center gap-1 text-center" aria-hidden="true">
        <span className="line-clamp-2 font-display text-4xl leading-none font-extrabold tracking-tight [overflow-wrap:anywhere]">{summary[0]}</span>
        <span className="text-[15px] text-muted-foreground">{summary[1]}</span>
      </div>
    </div>
  );
}

function EmptyRing({ plus = false, label }: { plus?: boolean; label?: string }) {
  return (
    <div className="relative mx-auto aspect-square w-full max-w-[34rem]" role={label ? "status" : undefined} aria-label={label}>
      <Ring tones={Array.from({ length: 8 }, () => "unknown")} width={2.9} className={label && "animate-pulse"} />
      {plus && <Plus className="absolute inset-0 m-auto size-20" strokeWidth={2.2} aria-hidden="true" />}
    </div>
  );
}

function AppGrid({ apps, toneOf, className }: { apps: InstalledApp[]; toneOf: (a: InstalledApp) => Tone; className?: string }) {
  return (
    <ul className={cn("grid grid-cols-3 gap-x-2 gap-y-5 sm:grid-cols-5 lg:grid-cols-4", className)} aria-label="Your Apps">
      {apps.map((a) => {
        const tone = toneOf(a);
        return (
          <li key={a.id}>
            <a href={a.url} className="group flex flex-col items-center gap-2 rounded-3xl text-center">
              <AppIcon name={a.name} src={a.icon} tone={tone} className="transition-transform duration-200 group-hover:scale-105" />
              <span className="line-clamp-2 text-[15px] leading-tight font-semibold break-words">{a.name}</span>
              {(tone === "bad" || tone === "off") && <span className="-mt-1.5 text-[13px] text-muted-foreground">{stateWords[tone]}</span>}
            </a>
          </li>
        );
      })}
    </ul>
  );
}

function LoadingGrid() {
  return (
    <div className="grid grid-cols-3 gap-x-2 gap-y-5 sm:grid-cols-5 lg:hidden" role="status" aria-label="Loading your Apps">
      {Array.from({ length: 6 }, (_, i) => (
        <div key={i} className="flex flex-col items-center gap-2">
          <span className="size-[76px] animate-pulse rounded-full bg-muted" />
          <span className="h-3.5 w-14 animate-pulse rounded-full bg-muted" />
        </div>
      ))}
    </div>
  );
}

function NoApps({ admin }: { admin: boolean }) {
  return (
    <div className="flex flex-col items-start gap-4">
      <p className="max-w-sm text-lg leading-relaxed text-muted-foreground">
        {admin
          ? "Your Hub is ready. Add an App from the Shop and it takes its place on the ring, for you and everyone you invite."
          : "There are no Apps here yet. When an Admin adds Apps for you, they show up right here."}
      </p>
      {admin && (
        <Button asChild size="lg">
          <Link to="/settings/shop">Browse the Shop</Link>
        </Button>
      )}
    </div>
  );
}

// How many problems Home shows before leading to all of them.
const problemsShown = 2;

/** Needs is what an Admin should do now: what the Hub cannot do without them first, then its problems. */
function Needs() {
  const user = useUser();
  const problems = useProblems();
  const manages = user.role === "admin" && user.secondFactor;
  const [kitOutdated, setKitOutdated] = React.useState(false);
  React.useEffect(() => {
    if (!manages) return;
    api
      .recoveryKit()
      .then((k) => setKitOutdated(!k.backupKeySaved && !!k.backupKey))
      .catch(() => setKitOutdated(false));
  }, [manages]);
  if (user.role !== "admin") return null;
  if (!manages)
    return (
      <PromptCard to="/security" icon={ShieldAlert} title="Turn on two-factor sign-in" detail="Admins need it to manage the Hub" />
    );
  if (!kitOutdated && !problems?.length) return null;
  const more = (problems?.length ?? 0) - problemsShown;
  return (
    <div className="flex flex-col gap-3">
      {problems?.slice(0, problemsShown).map((p) => <ProblemCard key={p.key} problem={p} />)}
      {more > 0 && (
        <Link to="/settings/alerts" className="self-start rounded-full py-2 font-semibold underline underline-offset-4">
          {more} more
        </Link>
      )}
      {kitOutdated && <RecoveryKitPrompt />}
    </div>
  );
}

// How often Home asks whether a phone has connected: often enough that the
// App is gone from the list when its User looks up from the phone.
const phonesEvery = 10_000;

/**
 * PhoneApps leads to Pairing for each App with a phone app that the User has
 * on no phone yet. It shows nothing until the Hub has said which those are.
 */
function PhoneApps({ apps: all }: { apps: InstalledApp[] }) {
  const [phones, setPhones] = React.useState<Device[]>();
  const load = React.useCallback(async () => setPhones((await api.devices()).devices), []);
  React.useEffect(() => void load().catch(() => undefined), [load]);
  useWatch(load, phonesEvery);

  const apps = phones ? withoutPhone(all, phones) : [];
  if (apps.length === 0) return null;
  return (
    <section aria-labelledby="phone-apps" className="flex flex-wrap items-center gap-x-2 gap-y-2">
      <h2 id="phone-apps" className="mr-1 flex items-center gap-2 text-[15px] text-muted-foreground">
        <Smartphone className="size-5" aria-hidden="true" />
        Put on your phone
      </h2>
      {apps.map((a) => (
        <Button key={a.id} asChild variant="secondary" size="sm">
          <Link to={`/pairing/${encodeURIComponent(a.id)}`} aria-label={`Connect your phone to ${a.name}`}>
            {a.name}
          </Link>
        </Button>
      ))}
    </section>
  );
}
