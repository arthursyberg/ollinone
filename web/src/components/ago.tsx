import { ago, when } from "@/lib/format";
import { useNow } from "@/lib/use-now";

/** Ago says how long ago a moment from the Hub was, with its date and time on hovering. */
export function Ago({ iso }: { iso: string }) {
  const now = useNow(60_000);
  return (
    <time dateTime={iso} title={when(iso)}>
      {ago(iso, now)}
    </time>
  );
}
