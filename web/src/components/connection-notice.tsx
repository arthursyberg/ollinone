import { CloudOff } from "lucide-react";
import * as React from "react";

import { api } from "@/api";
import { useAnnounced } from "@/lib/announce";
import { type Connection, connectionNotice } from "@/lib/connection";
import { useWatch } from "@/lib/use-watch";
import { useUser } from "@/session";

// How often an open page asks the Hub about its connection.
const watchEvery = 15_000;

/** ConnectionNotice tells every signed-in User, on every screen, while the Hub has no internet. */
export function ConnectionNotice() {
  const admin = useUser().role === "admin";
  const [hub, setHub] = React.useState<Connection | null>(null);
  // A failed check keeps what was shown: the page then says nothing new
  // about the Hub's connection, only that the page lost its own.
  const check = React.useCallback(async () => setHub(await api.internet()), []);
  React.useEffect(() => void check().catch(() => undefined), [check]);
  useWatch(check, watchEvery);
  const text = useAnnounced<HTMLParagraphElement>();
  const notice = connectionNotice(hub, admin);
  if (!notice) return null;
  return (
    <div className="mx-auto w-full max-w-6xl px-4 pb-2 sm:px-5" data-connection="offline">
      <div className="flex items-start gap-3 rounded-2xl bg-secondary px-4 py-3 text-[15px] leading-snug text-secondary-foreground">
        <CloudOff className="mt-0.5 size-5 shrink-0" aria-hidden="true" />
        <p ref={text}>
          <span className="font-semibold">{notice.title}</span> {notice.text}
        </p>
      </div>
    </div>
  );
}
