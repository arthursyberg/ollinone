import * as React from "react";

import { ago, when } from "@/lib/format";
import { useNow } from "@/lib/use-now";

/** Ago says how long ago a moment from the Hub was; tapping or activating it shows its exact date and time. */
export function Ago({ iso }: { iso: string }) {
  const now = useNow(60_000);
  const [open, setOpen] = React.useState(false);
  const relative = ago(iso, now);
  const exact = when(iso);
  return (
    <button
      type="button"
      aria-expanded={open}
      onClick={() => setOpen((was) => !was)}
      className="inline cursor-pointer rounded underline decoration-dotted underline-offset-4"
    >
      <time dateTime={iso}>{open ? exact : relative}</time>
      {!open && <span className="sr-only">, {exact}</span>}
    </button>
  );
}
