import { cn } from "@/lib/utils";

/** Tone is how a line went: fine, failed, or not yet at all. */
export type Tone = "ok" | "failed" | "none";

/** toneOf is the Tone of a backup or Test Restore glance's state. */
export function toneOf(state: "ok" | "failed" | "paused" | "skipped" | "never"): Tone {
  return state === "ok" || state === "failed" ? state : "none";
}

/** StatusDot marks a line with its Tone; the line's words must say it too. */
export function StatusDot({ tone }: { tone: Tone }) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        "mt-1.5 size-2.5 shrink-0 rounded-full",
        tone === "ok" && "bg-primary",
        tone === "failed" && "bg-attention ring-4 ring-attention/30",
        tone === "none" && "border-2 border-muted-foreground",
      )}
    />
  );
}
