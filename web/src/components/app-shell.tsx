import { Bell, LogOut, Search, ShieldCheck } from "lucide-react";
import * as React from "react";
import { Link, Outlet, useLocation, useNavigate } from "react-router";

import { AlertsProvider, useAlerts } from "@/alerts";
import { ConnectionNotice } from "@/components/connection-notice";
import { Loading } from "@/components/flow-screen";
import { PaletteProvider, usePalette } from "@/components/palette";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Wordmark } from "@/components/wordmark";
import { HubAppsProvider } from "@/hub-apps";
import { areaOf, areas } from "@/lib/sections";
import { cn } from "@/lib/utils";
import { useSession, useUser } from "@/session";

/**
 * AppShell frames every screen of a signed-in User: the wordmark home, the
 * palette, and for Admins the Hub's four areas, at the top or, on a phone,
 * along the bottom, and the Alerts indicator.
 */
export function AppShell() {
  const admin = useUser().role === "admin";
  return (
    <AlertsProvider>
      <HubAppsProvider>
        <PaletteProvider>
          <div className="flex min-h-dvh flex-col">
            <a
              href="#main"
              className="sr-only z-50 rounded-full bg-primary px-4 py-2 text-primary-foreground focus:not-sr-only focus:fixed focus:top-2 focus:left-2"
            >
              Skip to content
            </a>
            <TopBar />
            {admin && <CriticalBanner />}
            <ConnectionNotice />
            <main id="main" tabIndex={-1} className={cn("flex flex-1 flex-col outline-none", admin && "pb-24 short:pb-0 md:pb-0")}>
              <React.Suspense fallback={<Loading />}>
                <Outlet />
              </React.Suspense>
            </main>
            {admin && (
              <AreaNav className="fixed inset-x-0 bottom-0 z-40 bg-card px-3 pt-2 pb-[max(0.5rem,env(safe-area-inset-bottom))] short:static md:hidden" stacked />
            )}
          </div>
        </PaletteProvider>
      </HubAppsProvider>
    </AlertsProvider>
  );
}

function TopBar() {
  const user = useUser();
  const admin = user.role === "admin";
  return (
    <header className="sticky top-0 z-40 bg-background">
      <div className="mx-auto flex h-18 max-w-6xl items-center gap-1.5 px-4 sm:gap-2 sm:px-5">
        <Wordmark />
        {admin && <AreaNav className="ml-3 hidden md:block" />}
        <PaletteButton />
        {admin && <AlertsIndicator />}
        <UserMenu />
      </div>
    </header>
  );
}

/** AreaNav leads to the Hub's four areas; stacked puts each one's icon over its name. */
function AreaNav({ stacked = false, className }: { stacked?: boolean; className?: string }) {
  const here = areaOf(useLocation().pathname);
  return (
    <nav aria-label="Main" className={className}>
      <ul className="flex gap-1">
        {areas.map((a) => (
          <li key={a.area} className="flex-1">
            <Link
              to={a.to}
              aria-current={here === a.area ? "true" : undefined}
              className={cn(
                "flex min-h-11 items-center justify-center rounded-full px-4 font-medium",
                stacked && "min-h-14 flex-col gap-0.5 rounded-[20px] px-1 text-[13px] font-semibold",
                here === a.area ? "bg-primary text-primary-foreground" : "hover:bg-secondary",
              )}
            >
              {stacked && <a.icon className="size-5" aria-hidden="true" />}
              {a.label}
            </Link>
          </li>
        ))}
      </ul>
    </nav>
  );
}

const onMac = /Mac|iPhone|iPad/.test(navigator.platform);

function PaletteButton() {
  const open = usePalette();
  return (
    <button
      type="button"
      onClick={open}
      aria-label="Find or do anything"
      aria-keyshortcuts={onMac ? "Meta+K" : "Control+K"}
      className="ml-auto flex size-11 shrink-0 cursor-pointer items-center justify-center gap-2.5 rounded-full bg-card text-[15px] font-medium hover:bg-popover lg:w-auto lg:px-4.5"
    >
      <Search className="size-5 lg:size-4.5" aria-hidden="true" />
      <span className="hidden lg:inline">Find or do anything</span>
      <span className="hidden text-muted-foreground lg:inline">{onMac ? "⌘K" : "Ctrl K"}</span>
    </button>
  );
}

/** AlertsIndicator is the bell every screen shows an Admin, orange with how many things need them. */
export function AlertsIndicator() {
  const { alerts } = useAlerts();
  const count = alerts?.filter((a) => !a.snoozedUntil && !a.acknowledged).length ?? 0;
  const label = alerts === null ? "Alerts" : count === 0 ? "Alerts, nothing needs you" : `Alerts, ${count} need${count === 1 ? "s" : ""} you`;
  return (
    <Link
      to="/settings/alerts"
      aria-label={label}
      className={cn(
        "flex h-11 min-w-11 shrink-0 items-center justify-center gap-1 rounded-full font-bold sm:gap-1.5",
        count > 0 ? "bg-attention px-2.5 text-attention-foreground hover:bg-attention-hover sm:px-3.5" : "bg-card hover:bg-popover",
      )}
    >
      <Bell className="size-5" aria-hidden="true" />
      {count > 0 && <span aria-hidden="true">{count}</span>}
    </Link>
  );
}

/** UserMenu is the signed-in User: their sign-in security, and signing out. */
function UserMenu() {
  const user = useUser();
  const { signOut } = useSession();
  const navigate = useNavigate();
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button size="icon" aria-label={`Signed in as ${user.username}`} className="text-lg uppercase">
          {user.username.slice(0, 1)}
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        <DropdownMenuLabel>
          Signed in as <span className="font-semibold text-foreground">{user.username}</span>
          {user.role === "admin" && " (Admin)"}
        </DropdownMenuLabel>
        <DropdownMenuSeparator />
        <DropdownMenuItem onSelect={() => navigate("/security")}>
          <ShieldCheck aria-hidden="true" />
          Password and sign-in
        </DropdownMenuItem>
        <DropdownMenuItem
          onSelect={() => {
            void signOut().then(() => navigate("/sign-in", { replace: true }));
          }}
        >
          <LogOut aria-hidden="true" />
          Sign out
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function CriticalBanner() {
  const { alerts } = useAlerts();
  const critical = alerts?.filter((a) => a.severity === "critical");
  if (!critical?.length) return null;
  return (
    <Link to="/settings/alerts" className="sticky top-0 z-30 bg-attention px-4 py-2 text-center font-bold text-attention-foreground">
      Critical · {critical.length} {critical.length === 1 ? "problem" : "problems"} still open. View Alerts
    </Link>
  );
}
