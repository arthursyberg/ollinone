import { ShieldCheck } from "lucide-react";
import * as React from "react";

import { FlowScreen } from "@/components/flow-screen";
import { Button } from "@/components/ui/button";

/**
 * TrustCore shows, at the Core's own address, how a device gets to trust the
 * Core's certificate, then sends it to path at hubUrl over HTTPS. apps is the
 * domain the Apps are under, left out where only the Hub is needed.
 */
export function TrustCore({
  hubUrl,
  apps,
  path,
  kicker,
  lede,
}: {
  hubUrl: string;
  apps?: string;
  path: string;
  kicker: string;
  lede: React.ReactNode;
}) {
  const host = new URL(hubUrl).hostname;
  return (
    <FlowScreen icon={ShieldCheck} title="Trust this Core" kicker={kicker} lede={lede}>
      <ol className="list-decimal space-y-3 pl-5 text-[15px] [overflow-wrap:anywhere]">
        <li>Point <strong>{host}</strong>{apps && <> and <strong>*.{apps}</strong></>} at {window.location.hostname} in your router’s local DNS. Or add {apps ? <>the Hub and each App name, such as notes.{apps},</> : "that name"} to this device’s hosts file using the Core IP.</li>
        <li><a className="underline" href="/trust/ollinone-hub-root.crt" download>Download the public root</a>. Before trusting it, compare its SHA-256 fingerprint with the root on the Core using a trusted console. Stop if they differ or you can’t verify it.
          <details className="mt-2"><summary>Check the fingerprint</summary>
            On the Core in the project folder
            <code className="block my-2">docker compose -f deploy/compose.yaml exec -T caddy cat /data/caddy/pki/authorities/local/root.crt | openssl x509 -noout -fingerprint -sha256</code>
            On this device
            <code className="block my-2">openssl x509 -in ollinone-hub-root.crt -noout -fingerprint -sha256</code>
          </details>
        </li>
        <li>Import the verified root under trusted authorities for websites in device or browser settings. On iOS, install the profile and enable full trust in Certificate Trust Settings. Anyone holding the CA key could impersonate other sites. Remove it when retiring the Core.</li>
        <li>{apps && <>Visit {hubUrl} and each installed App over HTTPS. One root covers all of them. Repeat on every device. </>}Never bypass a certificate warning.</li>
      </ol>
      <Button asChild size="lg"><a href={hubUrl + path}>Continue over HTTPS</a></Button>
    </FlowScreen>
  );
}
