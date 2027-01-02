import * as React from "react";
import { Link } from "react-router";

import { useAlerts } from "@/alerts";
import { api } from "@/api";
import { Ago } from "@/components/ago";
import { Button } from "@/components/ui/button";
import { useHubApps } from "@/hub-apps";
import { useAnnounced } from "@/lib/announce";
import { type Fix, type Problem, problemsNow } from "@/lib/attention";
import { testRestoreSummary } from "@/lib/backup-status";
import { useAction } from "@/lib/use-action";

/** useProblems is everything that needs an Admin now, or null until the Hub has said. */
export function useProblems(): Problem[] | null {
  const { alerts } = useAlerts();
  const { statuses } = useHubApps();
  return React.useMemo(() => alerts && problemsNow(alerts, [...statuses.values()]), [alerts, statuses]);
}

/** useFix has the Hub do something about a problem, and says how that went. */
export function useFix() {
  const { reload } = useAlerts();
  const { statusChanged } = useHubApps();
  return React.useCallback(
    async (fix: Fix): Promise<string> => {
      try {
        switch (fix.do) {
          case "restart": {
            const { app } = await api.appAction(fix.appId, "restart");
            statusChanged(app);
            return app.state === "running" && app.health !== "unhealthy"
              ? `${app.name} was restarted and is running. An Alert about it clears once the Hub has checked it again.`
              : `${app.name} was restarted, but is not answering yet. Give it a minute, then look at its logs.`;
          }
          case "back-up":
            await api.takeBackup();
            return "A backup was taken. If a place still shows as failed, look at it under Backups.";
          case "test-restore": {
            const { results } = await api.testRestore();
            return testRestoreSummary(results, (name) => placeNames[name] ?? name).text;
          }
        }
      } finally {
        await reload();
      }
    },
    [reload, statusChanged],
  );
}

const placeNames: Record<string, string> = {
  "hub-disk": "the Hub's disk",
  external: "the external drive or share",
  bucket: "the bucket",
};

const fixLabels: Record<Fix["do"], { label: string; pending: string }> = {
  restart: { label: "Restart it", pending: "Restarting…" },
  "back-up": { label: "Back up now", pending: "Backing up…" },
  "test-restore": { label: "Test again", pending: "Testing…" },
};

/** ProblemCard is one thing that needs an Admin, with the button that may fix it. */
export function ProblemCard({ problem }: { problem: Problem }) {
  const fix = useFix();
  const { reload } = useAlerts();
  const alert = problem.alert;
  const response = useAction(async (choice: "snooze" | "acknowledge") => {
    if (!alert) return;
    try {
      await api.respondAlert(alert.id, choice);
    } finally {
      await reload();
    }
  });
  const [said, setSaid] = React.useState("");
  const action = useAction(async (f: Fix) => {
    setSaid("");
    setSaid(await fix(f));
  });
  const text = useAnnounced<HTMLParagraphElement>();
  const labels = problem.fix && fixLabels[problem.fix.do];
  return (
    <div className="flex flex-col gap-3.5 rounded-3xl bg-attention p-5 text-attention-foreground">
      <div>
        {alert && <p className="font-bold">
          {alert.severity === "critical" ? "Critical" : "Warning"}
          {alert.acknowledged && " · Acknowledged"}
        </p>}
        <p className="text-lg leading-snug font-bold [overflow-wrap:anywhere]">{problem.message}</p>
        {problem.since && (
          <p className="mt-1 text-[15px]">
            Since <Ago iso={problem.since} />
          </p>
        )}
      </div>
      {response.error && <p role="alert">{response.error}</p>}
      {(said || action.error) && (
        <p ref={text} className="text-[15px] leading-snug font-semibold">
          {action.error || said}
        </p>
      )}
      <div className="flex flex-wrap gap-2">
        {alert && !alert.acknowledged && (
          <Button variant="onAttentionOutline" disabled={response.pending} onClick={() => void response.run("acknowledge")}>
            Acknowledge
          </Button>
        )}
        {alert?.severity === "warning" && !alert.acknowledged && (
          <Button variant="onAttentionOutline" disabled={response.pending} onClick={() => void response.run("snooze")}>
            Snooze for 1 hour
          </Button>
        )}
        {problem.fix && labels && (
          <Button variant="onAttention" disabled={action.pending} onClick={() => void action.run(problem.fix!)}>
            {action.pending ? labels.pending : labels.label}
          </Button>
        )}
        <Button asChild variant={problem.fix ? "onAttentionOutline" : "onAttention"}>
          <Link to={problem.look.to}>{problem.look.label}</Link>
        </Button>
      </div>
    </div>
  );
}
