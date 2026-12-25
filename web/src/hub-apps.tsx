import * as React from "react";

import { api, type AppStatus, type InstalledApp } from "@/api";
import type { Loaded } from "@/lib/use-load";
import { errorText, useUser } from "@/session";

interface HubAppsValue {
  /** The Apps the signed-in User may open. */
  mine: Loaded<InstalledApp[]>;
  /** Every installed App, for an Admin; empty for other Users. */
  all: InstalledApp[];
  /** How each App is doing, by id, once the Hub has said. Admins only. */
  statuses: ReadonlyMap<string, AppStatus>;
  /** Whether every App's status has been asked for and answered, or failed to be. */
  checked: boolean;
  /** reload asks for the Apps again, and for an Admin how each is doing. */
  reload: () => Promise<void>;
  /** statusChanged records a status the Hub just answered, such as after a restart. */
  statusChanged: (st: AppStatus) => void;
}

const HubAppsContext = React.createContext<HubAppsValue | null>(null);

/**
 * HubAppsProvider holds the Apps and how they are doing for Home, System and
 * the palette. A status is measured when asked for, which can take a while:
 * the Apps show first, and each status as it comes.
 */
export function HubAppsProvider({ children }: { children: React.ReactNode }) {
  const user = useUser();
  const manages = user.role === "admin" && user.secondFactor;
  const [mine, setMine] = React.useState<Loaded<InstalledApp[]>>({ state: "loading" });
  const [all, setAll] = React.useState<InstalledApp[]>([]);
  const [statuses, setStatuses] = React.useState<ReadonlyMap<string, AppStatus>>(new Map());
  const [checked, setChecked] = React.useState(false);
  const statusChanged = React.useCallback((st: AppStatus) => setStatuses((m) => new Map(m).set(st.id, st)), []);

  // Only the last reload counts: an earlier one still answering is out of date.
  const turn = React.useRef(0);
  const reload = React.useCallback(async () => {
    const now = ++turn.current;
    const current = () => now === turn.current;
    const checkAll = async () => {
      if (!manages) return;
      const { apps } = await api.allApps();
      if (!current()) return;
      setAll(apps);
      setStatuses((m) => new Map([...m].filter(([id]) => apps.some((a) => a.id === id))));
      await Promise.all(
        apps.map((a) =>
          api
            .appStatus(a.id)
            .then(({ app }) => current() && statusChanged(app))
            .catch(() => {
              // Its segment stays as unknown; the App's own page says why.
            }),
        ),
      );
    };
    await Promise.all([
      api
        .apps()
        .then(({ apps }) => current() && setMine({ state: "loaded", data: apps }))
        .catch((err) => current() && setMine({ state: "failed", message: errorText(err) })),
      checkAll().catch(() => {
        // Without it the Apps still open.
      }),
    ]);
    if (current()) setChecked(true);
  }, [manages, statusChanged]);

  const value = React.useMemo(
    () => ({ mine, all, statuses, checked, reload, statusChanged }),
    [mine, all, statuses, checked, reload, statusChanged],
  );
  return <HubAppsContext.Provider value={value}>{children}</HubAppsContext.Provider>;
}

export function useHubApps(): HubAppsValue {
  const v = React.useContext(HubAppsContext);
  if (!v) throw new Error("useHubApps outside HubAppsProvider");
  return v;
}
