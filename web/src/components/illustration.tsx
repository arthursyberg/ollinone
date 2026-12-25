import type { LucideIcon } from "lucide-react";

import { Ring } from "@/components/ring";
import type { Tone } from "@/lib/attention";
import { cn } from "@/lib/utils";

/**
 * Illustration is a full-screen step's picture: the ring around an icon. In
 * a flow of several steps the ring closes as they go by.
 */
export function Illustration({
  icon: Icon,
  progress,
  className,
}: {
  icon: LucideIcon;
  progress?: { step: number; of: number };
  className?: string;
}) {
  const tones: Tone[] = progress
    ? Array.from({ length: progress.of }, (_, i) => (i < progress.step ? "ok" : "off"))
    : ["ok", "ok", "ok"];
  return (
    <div className={cn("relative mx-auto size-[132px] shrink-0", className)} aria-hidden="true">
      <Ring tones={tones} width={7} />
      <Icon className="absolute inset-0 m-auto size-12" strokeWidth={2.2} />
    </div>
  );
}
