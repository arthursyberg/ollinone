import { segmentPath } from "@/lib/ring";
import type { Tone } from "@/lib/attention";
import { cn } from "@/lib/utils";

const strokes: Record<Tone, string> = {
  ok: "stroke-primary",
  bad: "stroke-attention",
  off: "stroke-quiet",
  unknown: "stroke-quiet",
};

/**
 * Ring is OllinOne's own picture: a ring with a segment for each thing it
 * stands for, such as an App, in that thing's tone. It is drawn on a square
 * 100 across; the words around it must say what it shows.
 */
export function Ring({ tones, width = 3, className }: { tones: Tone[]; width?: number; className?: string }) {
  const radius = 50 - width / 2;
  // The round ends of a line reach half its width into the gap at each side.
  const gap = tones.length === 1 ? 14 : Math.min(((width * 1.9) / radius) * (180 / Math.PI), 200 / tones.length);
  return (
    <svg viewBox="0 0 100 100" className={cn("size-full", className)} fill="none" strokeLinecap="round" aria-hidden="true">
      {tones.map((tone, i) => (
        <path
          key={i}
          d={segmentPath(50, radius, i, tones.length, gap)}
          pathLength={1}
          strokeWidth={tone === "off" || tone === "unknown" ? width / 3 : width}
          className={cn("ring-segment", strokes[tone])}
        />
      ))}
    </svg>
  );
}
