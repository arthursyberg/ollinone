import { Download, Printer } from "lucide-react";

import type { RecoveryKit } from "@/api";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { download, kitInstructions, kitKeys, recoveryKitText } from "@/lib/recovery-kit";

/**
 * RecoveryKitSheet shows the keys of a Recovery Kit with buttons to print
 * and download them. Printing gives one page of its own, with instructions
 * for someone who never ran the Hub: the rest of the screen must be
 * print:hidden. update says the kit holds only the keys that change, to
 * keep with an earlier one.
 */
export function RecoveryKitSheet({ kit, update = false }: { kit: RecoveryKit; update?: boolean }) {
  const shown = kitKeys(kit);
  return (
    <>
      <div className="flex flex-col gap-3 print:hidden">
        {shown.map((k) => (
          <Card key={k.key} className="flex flex-col gap-1.5 border-dashed p-4">
            <p className="text-[15px] font-semibold">{k.label}</p>
            <p className="font-mono text-lg leading-snug tracking-wide [overflow-wrap:anywhere]">{k.value}</p>
            <p className="text-sm leading-snug text-muted-foreground">{k.use}</p>
          </Card>
        ))}
        <div className="flex flex-wrap gap-2">
          <Button type="button" variant="secondary" onClick={() => window.print()}>
            <Printer aria-hidden="true" />
            Print
          </Button>
          <Button
            type="button"
            variant="secondary"
            onClick={() => download("ollinone-recovery-kit.txt", recoveryKitText(kit, location.origin, new Date()))}
          >
            <Download aria-hidden="true" />
            Download
          </Button>
        </div>
      </div>

      <section data-recovery-kit-page className="hidden break-inside-avoid text-sm leading-snug [overflow-wrap:anywhere] print:block">
        <p className="font-display text-base font-extrabold">OllinOne</p>
        <h1 className="font-display text-2xl font-extrabold">{update ? "Recovery Kit: new key" : "Recovery Kit"}</h1>
        <p className="mt-1">
          For the Hub at <strong>{kit.hubUrls?.length ? kit.hubUrls.join(", ") : location.origin}</strong>
          {kit.adminUsername && (
            <>
              , whose Admin signs in as <strong>{kit.adminUsername}</strong>
            </>
          )}
          . Printed {new Date().toLocaleDateString(undefined, { dateStyle: "long" })}.
        </p>
        <p className="mt-1">
          Keep this page outside the Hub, somewhere safe. Anyone holding it can take over your Hub.
          {update && " It replaces only the key below: keep the rest of your earlier Recovery Kit with it."}
        </p>
        {shown.map((k) => (
          <div key={k.key} className="mt-3 break-inside-avoid rounded-xl border-2 px-4 py-2.5">
            <h2 className="font-display text-base font-extrabold">{k.label}</h2>
            <p className="my-1 font-mono text-lg leading-snug tracking-wide">{k.value}</p>
            <p>{k.use}</p>
          </div>
        ))}
        {kitInstructions(kit, location.origin).map((part) => (
          <div key={part.title} className="mt-3 break-inside-avoid">
            <h2 className="font-display text-base font-extrabold">{part.title}</h2>
            <ol className="mt-0.5 list-decimal pl-5">
              {part.steps.map((s) => (
                <li key={s}>{s}</li>
              ))}
            </ol>
          </div>
        ))}
      </section>
    </>
  );
}
