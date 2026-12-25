import { ArrowLeft, type LucideIcon } from "lucide-react";
import * as React from "react";

import { Illustration } from "@/components/illustration";
import { Wordmark } from "@/components/wordmark";
import { Button } from "@/components/ui/button";
import { useScreenTitle } from "@/lib/use-screen-title";

/**
 * FlowScreen is a full-screen step, such as sign-in: one question per
 * screen, with a kicker, a big heading, a short lede and the main action at
 * the bottom, laid out for a phone first. In a flow of several steps,
 * progress says which one this is, and onBack goes to the one before.
 */
export function FlowScreen({
  icon,
  kicker,
  title,
  lede,
  progress,
  onBack,
  children,
}: {
  icon: LucideIcon;
  kicker?: string;
  title: string;
  lede?: React.ReactNode;
  progress?: { step: number; of: number };
  onBack?: () => void;
  children?: React.ReactNode;
}) {
  const heading = useScreenTitle(title);
  return (
    <div className="flex min-h-dvh flex-col print:block print:min-h-0">
      <header className="mx-auto flex h-16 w-full max-w-md shrink-0 items-center justify-center px-6 print:hidden">
        {progress ? (
          <>
            <span className="w-11">
              {onBack && (
                <Button type="button" variant="secondary" size="icon" aria-label="Back" onClick={onBack}>
                  <ArrowLeft aria-hidden="true" />
                </Button>
              )}
            </span>
            <Progress {...progress} />
            <span className="w-11" aria-hidden="true" />
          </>
        ) : (
          <Wordmark />
        )}
      </header>
      <main className="mx-auto flex w-full max-w-md flex-1 flex-col px-6 pb-8 print:block print:max-w-none print:p-0">
        <Illustration icon={icon} progress={progress} className="mt-3 mb-8 print:hidden" />
        {kicker && <p className="font-display text-[13px] font-semibold text-muted-foreground print:hidden">{kicker}</p>}
        <h1
          ref={heading}
          tabIndex={-1}
          className="mt-1 mb-2 font-display text-[34px] leading-[1.08] font-extrabold text-balance tracking-tight break-words outline-none print:hidden"
        >
          {title}
        </h1>
        {lede && <p className="mb-5 text-base leading-relaxed text-muted-foreground print:hidden">{lede}</p>}
        {children}
      </main>
    </div>
  );
}

/** Progress says which step this is; the ring under it shows it to the eye. */
function Progress({ step, of }: { step: number; of: number }) {
  return (
    <div
      role="progressbar"
      aria-label="Setup"
      aria-valuemin={1}
      aria-valuemax={of}
      aria-valuenow={step}
      aria-valuetext={`Step ${step} of ${of}`}
      className="flex flex-1 items-center justify-center text-[15px] font-semibold text-muted-foreground"
    >
      {step} of {of}
    </div>
  );
}

/** Loading fills the screen while the Hub answers. */
export function Loading({ label = "Loading…" }: { label?: string }) {
  return (
    <div className="flex min-h-[50dvh] items-center justify-center" role="status">
      <span className="size-3 animate-pulse rounded-full bg-primary" aria-hidden="true" />
      <span className="ml-3 text-muted-foreground">{label}</span>
    </div>
  );
}
