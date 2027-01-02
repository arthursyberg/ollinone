import { Check } from "lucide-react";
import * as React from "react";

import { useAlerts } from "@/alerts";
import { Illustration } from "@/components/illustration";
import { Loading } from "@/components/flow-screen";
import { PageHeader } from "@/components/page-header";
import { ProblemCard, useProblems } from "@/components/problem-card";
import { PushCard } from "@/components/push-card";
import { useHubApps } from "@/hub-apps";

/**
 * AlertsPage lists what needs an Admin, each with what may fix it. An Alert
 * clears by itself once what raised it is fixed.
 */
export function AlertsPage() {
  const problems = useProblems();
  const { alerts, history, reload } = useAlerts();
  const snoozed = alerts?.filter((a) => a.snoozedUntil);
  const apps = useHubApps().reload;
  React.useEffect(() => {
    void reload();
    void apps();
  }, [reload, apps]);
  return (
    <div className="flex flex-col gap-6">
      <PageHeader title="Alerts" lede="What needs you. Each one clears by itself once it is fixed." />
      {problems === null && <Loading />}
      {problems?.length === 0 && (
        <div className="flex flex-col items-center gap-2 py-8 text-center">
          <Illustration icon={Check} className="mb-3" />
          <p className="font-display text-2xl font-extrabold tracking-tight">Nothing needs you</p>
          <p className="text-muted-foreground">Alerts show up here, and on the bell at the top.</p>
        </div>
      )}
      {problems && problems.length > 0 && (
        <ul className="flex flex-col gap-3">
          {problems.map((p) => (
            <li key={p.key}>
              <ProblemCard problem={p} />
            </li>
          ))}
        </ul>
      )}
      {!!snoozed?.length && (
        <section className="space-y-3">
          <h2 className="text-xl font-bold">Snoozed warnings</h2>
          {snoozed.map((a) => <p key={a.id} className="[overflow-wrap:anywhere]">
            Until {new Date(a.snoozedUntil!).toLocaleString()} · {a.message}
          </p>)}
        </section>
      )}
      <PushCard />
      {history.length > 0 && (
        <section className="space-y-3">
          <h2 className="text-xl font-bold">History</h2>
          {history.map((a) => <p key={a.id} className="[overflow-wrap:anywhere]">
            <strong>Info · Resolved {new Date(a.updatedAt).toLocaleString()}</strong><br />
            {a.message}
          </p>)}
        </section>
      )}
    </div>
  );
}
