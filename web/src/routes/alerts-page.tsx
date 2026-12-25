import { Check } from "lucide-react";
import * as React from "react";

import { useAlerts } from "@/alerts";
import { Illustration } from "@/components/illustration";
import { Loading } from "@/components/flow-screen";
import { PageHeader } from "@/components/page-header";
import { ProblemCard, useProblems } from "@/components/problem-card";
import { useHubApps } from "@/hub-apps";

/**
 * AlertsPage lists what needs an Admin, each with what may fix it. An Alert
 * clears by itself once what raised it is fixed.
 */
export function AlertsPage() {
  const problems = useProblems();
  const { reload } = useAlerts();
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
    </div>
  );
}
