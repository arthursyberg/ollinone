import { BellRing } from "lucide-react";
import * as React from "react";

import { api } from "@/api";
import { LoadFailed } from "@/components/load-failed";
import { SectionHeading } from "@/components/page-header";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { type PushState, syncPush, turnPushOff, turnPushOn } from "@/lib/push";
import { thisBrowser } from "@/lib/push-browser";
import { useAction } from "@/lib/use-action";
import { errorText } from "@/session";

/** PushCard is where an Admin has Critical Alerts pushed to this browser. */
export function PushCard() {
  const [state, setState] = React.useState<PushState | null>(null);
  const [failed, setFailed] = React.useState("");
  const load = React.useCallback(async () => {
    setFailed("");
    try {
      setState(await syncPush(thisBrowser, api));
    } catch (err) {
      setFailed(errorText(err));
    }
  }, []);
  React.useEffect(() => void load(), [load]);
  const change = useAction(async (on: boolean) => setState(await (on ? turnPushOn : turnPushOff)(thisBrowser, api)));
  return (
    <section aria-labelledby="push" className="flex flex-col gap-3">
      <SectionHeading
        id="push"
        title="Push to this browser"
        lede="Get Critical Alerts here even while the Hub is closed. Warnings never interrupt you."
      />
      {failed && <LoadFailed message={failed} retry={() => void load()} />}
      {!failed && state === null && <div className="h-16 animate-pulse rounded-2xl bg-muted" role="status" aria-label="Loading" />}
      {!failed && state !== null && (
        <Card className="flex flex-col gap-4 p-5">
          <p>{says[state]}</p>
          {change.error && <Alert variant="destructive">{change.error}</Alert>}
          {(state === "off" || state === "on") && (
            <Button
              className="self-start"
              variant={state === "on" ? "outline" : "default"}
              disabled={change.pending}
              onClick={() => void change.run(state === "off")}
            >
              <BellRing aria-hidden="true" />
              {state === "on" ? "Turn pushes off" : change.pending ? "Waiting for your browser…" : "Turn pushes on"}
            </Button>
          )}
        </Card>
      )}
    </section>
  );
}

const says: Record<PushState, string> = {
  on: "Critical Alerts are pushed here, and again every 6 hours until you acknowledge them. It stops when you sign out or your sign-in here ends, after 30 days at most.",
  off: "Critical Alerts only show in the Hub. Your browser will ask whether the Hub may show notifications.",
  blocked: "This browser blocks notifications from the Hub. Allow them in the browser's settings for this site, then reload this page.",
  unsupported: "This browser cannot receive pushes here. On an iPhone or iPad, add the Hub to the Home Screen and open it from there.",
};
