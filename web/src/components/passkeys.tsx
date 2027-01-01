import { Fingerprint, TriangleAlert } from "lucide-react";
import * as React from "react";

import { api, type Passkey } from "@/api";
import { LoadFailed } from "@/components/load-failed";
import { SectionHeading } from "@/components/page-header";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { whenDay } from "@/lib/format";
import { passkeysWork, registerPasskey } from "@/lib/passkey-prompt";
import { useAction } from "@/lib/use-action";
import { errorText, useSession } from "@/session";

type Data =
  | { state: "loading" }
  | { state: "failed"; message: string }
  | { state: "loaded"; passkeys: Passkey[]; domain: string; temporaryDomain: boolean };

/** Passkeys is a User's own list of Passkeys, where they add and remove them. */
export function Passkeys() {
  const { userChanged } = useSession();
  const [data, setData] = React.useState<Data>({ state: "loading" });
  const [warning, setWarning] = React.useState(false);
  const [notice, setNotice] = React.useState("");
  const load = React.useCallback(async () => {
    try {
      setData({ state: "loaded", ...(await api.passkeys()) });
    } catch (err) {
      setData({ state: "failed", message: errorText(err) });
    }
  }, []);
  React.useEffect(() => void load(), [load]);

  const changed = async (said: string) => {
    setNotice(said);
    await load();
    userChanged((await api.session()).user);
  };
  const add = useAction(async (acceptTemporaryDomain: boolean) => {
    setNotice("");
    await registerPasskey(acceptTemporaryDomain);
    setWarning(false);
    await changed("Your Passkey is ready. Use it the next time you sign in.");
  });
  const remove = useAction(async (p: Passkey) => {
    setNotice("");
    await api.removePasskey(p.id);
    await changed(`The Passkey “${p.name}” no longer signs you in. You can also delete it from the device.`);
  });
  const warned = React.useRef<HTMLDivElement>(null);
  React.useEffect(() => {
    if (warning) warned.current?.focus();
  }, [warning]);

  return (
    <section aria-labelledby="passkeys" className="flex flex-col gap-3">
      <SectionHeading
        id="passkeys"
        title="Passkeys"
        lede="Sign in with your fingerprint, face or device PIN. There is nothing to type and nothing to steal."
      />
      {data.state === "loading" && <div className="h-16 animate-pulse rounded-2xl bg-muted" role="status" aria-label="Loading" />}
      {data.state === "failed" && <LoadFailed message={data.message} retry={() => void load()} />}
      {data.state === "loaded" && (
        <Card className="flex flex-col gap-4 p-5">
          {data.passkeys.length > 0 && (
            <ul className="divide-y divide-border">
              {data.passkeys.map((p) => (
                <li key={p.id} className="flex flex-wrap items-center gap-3 py-3 first:pt-0">
                  <span className="flex size-10 shrink-0 items-center justify-center rounded-full bg-secondary">
                    <Fingerprint className="size-5 text-primary" aria-hidden="true" />
                  </span>
                  <span className="min-w-0 flex-1">
                    <span className="block font-semibold break-words">{p.name}</span>
                    <span className="block text-sm text-muted-foreground [overflow-wrap:anywhere]">
                      {p.here
                        ? `Added ${whenDay(p.createdAt)}${p.lastUsedAt ? ` · last used ${whenDay(p.lastUsedAt)}` : ""}`
                        : `Works only at ${p.domain}. Add a new one for this address.`}
                    </span>
                  </span>
                  <Button
                    variant="outline"
                    size="sm"
                    disabled={remove.pending}
                    onClick={() => void remove.run(p)}
                    aria-label={`Remove the Passkey ${p.name}`}
                  >
                    Remove
                  </Button>
                </li>
              ))}
            </ul>
          )}
          {notice && <Alert>{notice}</Alert>}
          {remove.error && <Alert variant="destructive">{remove.error}</Alert>}
          {add.error && <Alert variant="destructive">{add.error}</Alert>}
          {!passkeysWork() || !data.domain ? (
            <p className="text-muted-foreground">This browser cannot use Passkeys at this address. Use an authenticator app instead.</p>
          ) : warning ? (
            <div ref={warned} tabIndex={-1} role="group" aria-labelledby="temporary-domain" className="flex flex-col gap-3 outline-none">
              <p id="temporary-domain" className="flex items-start gap-2 font-bold">
                <TriangleAlert className="mt-0.5 size-5 shrink-0" aria-hidden="true" />
                This address is temporary
              </p>
              <p className="[overflow-wrap:anywhere]">
                A Passkey made here works only at <strong>{data.domain}</strong>. If your Hub gets its own domain, or you
                open it at another address, you will have to register again there. An authenticator app works at every
                address, so set that up too.
              </p>
              <div className="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
                <Button variant="ghost" onClick={() => setWarning(false)}>
                  Cancel
                </Button>
                <Button disabled={add.pending} onClick={() => void add.run(true)}>
                  {add.pending ? "Waiting for your device…" : "Register anyway"}
                </Button>
              </div>
            </div>
          ) : (
            <Button
              className="self-start"
              disabled={add.pending}
              onClick={() => (data.temporaryDomain ? setWarning(true) : void add.run(false))}
            >
              <Fingerprint aria-hidden="true" />
              {add.pending ? "Waiting for your device…" : "Add a Passkey"}
            </Button>
          )}
        </Card>
      )}
    </section>
  );
}
