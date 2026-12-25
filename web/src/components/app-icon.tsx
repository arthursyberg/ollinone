import * as React from "react";

import type { Tone } from "@/lib/attention";
import { cn } from "@/lib/utils";

/**
 * AppIcon is an App's icon on a round disc, or its initial when it has none.
 * The disc takes the App's tone: orange when it fails, faded when stopped.
 * What it means must be said in words too.
 */
export function AppIcon({
  name,
  src,
  tone = "ok",
  className,
}: {
  name: string;
  src?: string;
  tone?: Tone;
  className?: string;
}) {
  const [failed, setFailed] = React.useState(!src);
  return (
    <span
      className={cn(
        "@container flex size-[76px] shrink-0 items-center justify-center overflow-hidden rounded-full transition-colors",
        tone === "bad" ? "bg-attention text-attention-foreground" : tone === "off" ? "bg-secondary text-muted-foreground" : "bg-primary text-primary-foreground",
        className,
      )}
      aria-hidden="true"
    >
      {failed ? (
        <span className="font-display text-[44cqw] leading-none font-extrabold uppercase">{name.trim().slice(0, 1) || "?"}</span>
      ) : (
        <img
          src={src}
          alt=""
          className={cn("size-[60%] rounded-[24%] object-contain", tone === "off" && "opacity-60 grayscale")}
          onError={() => setFailed(true)}
        />
      )}
    </span>
  );
}
