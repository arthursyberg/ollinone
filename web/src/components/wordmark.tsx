import { Link } from "react-router";

import { cn } from "@/lib/utils";

/** Mark is the ring as a small sign: three segments, one of them orange. */
export function Mark({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 32 32" className={cn("size-7", className)} fill="none" strokeWidth={5} strokeLinecap="round" aria-hidden="true">
      <path d="M16 4a12 12 0 0 1 11.2 16.3" className="stroke-primary" />
      <path d="M22 26.4A12 12 0 0 1 5 20.9" className="stroke-attention" />
      <path d="M4.3 13.5A12 12 0 0 1 9 6.3" className="stroke-primary" />
    </svg>
  );
}

/** Wordmark is the Hub's name beside its mark; it leads home. */
export function Wordmark({ className }: { className?: string }) {
  return (
    <Link
      to="/"
      aria-label="OllinOne, home"
      className={cn(
        "flex min-h-11 items-center gap-2 rounded-full pr-1 font-display text-lg font-extrabold tracking-tight sm:gap-2.5 sm:pr-2 sm:text-xl",
        className,
      )}
    >
      <Mark />
      OllinOne
    </Link>
  );
}
