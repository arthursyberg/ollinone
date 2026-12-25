import * as React from "react";

import { api, type Alert } from "@/api";
import { useUser } from "@/session";

interface AlertsValue {
  /** The Alerts raised, or null until known (and for Users who are not Admins). */
  alerts: Alert[] | null;
  /** reload asks the Hub again now, such as after a fix. */
  reload: () => Promise<void>;
}

const AlertsContext = React.createContext<AlertsValue>({ alerts: null, reload: async () => {} });

// How often an open page asks the Hub for its Alerts.
const pollEvery = 60_000;

/**
 * AlertsProvider keeps an Admin's view of the Hub's Alerts current, for
 * the indicator every screen shows. Users who are not Admins see none.
 */
export function AlertsProvider({ children }: { children: React.ReactNode }) {
  const user = useUser();
  // Admin screens, Alerts included, open only with a second factor.
  const canSee = user.role === "admin" && user.secondFactor;
  const [alerts, setAlerts] = React.useState<Alert[] | null>(null);
  const reload = React.useCallback(async () => {
    if (!canSee) return setAlerts(null);
    try {
      setAlerts((await api.alerts()).alerts);
    } catch {
      // Keep what was shown; the next poll tries again.
    }
  }, [canSee]);
  React.useEffect(() => {
    void reload();
    if (!canSee) return;
    const timer = setInterval(() => void reload(), pollEvery);
    const onVisible = () => document.visibilityState === "visible" && void reload();
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [canSee, reload]);
  const value = React.useMemo(() => ({ alerts, reload }), [alerts, reload]);
  return <AlertsContext.Provider value={value}>{children}</AlertsContext.Provider>;
}

export function useAlerts(): AlertsValue {
  return React.useContext(AlertsContext);
}
