import * as React from "react";

import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { useAction } from "@/lib/use-action";
import { cn } from "@/lib/utils";

/**
 * Dialog asks before a step that matters, over the page: the browser's own
 * modal <dialog>, which keeps focus inside, closes on Escape and gives the
 * focus back after. (Radix's dialog locks scrolling with an injected
 * <style>, which the Hub's Content-Security-Policy refuses.)
 */
function resolveReturnTarget(): HTMLElement | null {
  const active = document.activeElement instanceof HTMLElement ? document.activeElement : null;
  if (!active) return null;
  // When opened from a DropdownMenuItem, the menu unmounts on close; resolve its trigger instead.
  const triggerId = active.closest('[role="menu"]')?.getAttribute("aria-labelledby");
  const trigger = triggerId ? document.getElementById(triggerId) : null;
  return trigger instanceof HTMLElement ? trigger : active;
}

export function Dialog({
  open,
  onClose,
  busy = false,
  pressOutside = false,
  title,
  description,
  children,
  className,
}: {
  open: boolean;
  onClose: () => void;
  /** While busy, nothing closes it: the step it started is still running. */
  busy?: boolean;
  /** Pressing outside closes it too: for one with nothing typed into it to lose. */
  pressOutside?: boolean;
  title: string;
  description?: React.ReactNode;
  children: React.ReactNode;
  className?: string;
}) {
  const ref = React.useRef<HTMLDialogElement>(null);
  const returnTo = React.useRef<HTMLElement | null>(null);
  const id = React.useId();
  React.useLayoutEffect(() => {
    const d = ref.current;
    if (!d) return;
    if (open && !d.open) {
      returnTo.current = resolveReturnTarget();
      d.showModal();
    } else if (!open && d.open) {
      d.close();
      if (returnTo.current?.isConnected) returnTo.current.focus();
      returnTo.current = null;
    }
  }, [open]);
  return (
    <dialog
      ref={ref}
      aria-labelledby={`${id}-title`}
      aria-describedby={description ? `${id}-description` : undefined}
      onCancel={(e) => {
        e.preventDefault();
        if (!busy) onClose();
      }}
      onClose={() => open && onClose()}
      onMouseDown={(e) => pressOutside && !busy && isOutside(e) && onClose()}
      className={cn(
        "fixed inset-0 m-auto h-fit max-h-[calc(100dvh-2rem)] w-[calc(100%-2rem)] max-w-md overflow-y-auto rounded-[28px] bg-popover p-0 text-popover-foreground shadow-soft backdrop:bg-black/50",
        className,
      )}
    >
      {open && (
        <div className="p-6">
          <h2 id={`${id}-title`} className="font-display text-2xl leading-tight font-extrabold tracking-tight [overflow-wrap:anywhere]">
            {title}
          </h2>
          {description && (
            <div id={`${id}-description`} className="mt-2 leading-relaxed text-muted-foreground [overflow-wrap:anywhere] [&>*+p]:mt-3 [&>*+ul]:mt-3">
              {description}
            </div>
          )}
          <div className="mt-5 [overflow-wrap:anywhere]">{children}</div>
        </div>
      )}
    </dialog>
  );
}

/** isOutside says whether a press on a dialog was on the backdrop around it, not on its scrollbar. */
function isOutside(e: React.MouseEvent<HTMLDialogElement>): boolean {
  const box = e.currentTarget.getBoundingClientRect();
  return e.clientX < box.left || e.clientX > box.right || e.clientY < box.top || e.clientY > box.bottom;
}

/** DialogActions is the row of buttons a Dialog ends with, the main one last. */
export function DialogActions({ children }: { children: React.ReactNode }) {
  return <div className="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">{children}</div>;
}

/**
 * ConfirmDialog is a Dialog with nothing to fill in: it runs confirm on its
 * main button, closes once that worked and says what went wrong otherwise.
 * It stays open when confirm answers false: there is more to ask.
 */
export function ConfirmDialog({
  open,
  onClose,
  title,
  children,
  confirmLabel,
  pendingLabel = "Working…",
  destructive = false,
  confirm,
}: {
  open: boolean;
  onClose: () => void;
  title: string;
  /** children say what the step does. */
  children: React.ReactNode;
  confirmLabel: string;
  pendingLabel?: string;
  destructive?: boolean;
  confirm: () => Promise<void | false>;
}) {
  const action = useAction(async () => {
    if ((await confirm()) !== false) onClose();
  });
  const { setError } = action;
  React.useLayoutEffect(() => {
    if (open) setError("");
  }, [open, setError]);
  return (
    <Dialog open={open} onClose={onClose} busy={action.pending} pressOutside title={title} description={children}>
      {action.error && (
        <Alert variant="destructive" className="mb-4">
          {action.error}
        </Alert>
      )}
      <DialogActions>
        <Button type="button" variant="secondary" onClick={onClose} disabled={action.pending}>
          Cancel
        </Button>
        <Button
          type="button"
          variant={destructive ? "destructive" : "default"}
          disabled={action.pending}
          onClick={() => void action.run()}
        >
          {action.pending ? pendingLabel : confirmLabel}
        </Button>
      </DialogActions>
    </Dialog>
  );
}

/** ConfirmButton is a button whose step cannot be taken back, so a ConfirmDialog asks first. */
export function ConfirmButton({
  title,
  question,
  confirmLabel,
  pendingLabel,
  confirm,
  ...button
}: {
  title: string;
  question: React.ReactNode;
  confirmLabel: string;
  pendingLabel?: string;
  confirm: () => Promise<void | false>;
} & Omit<React.ComponentProps<typeof Button>, "onClick" | "title">) {
  const [asking, setAsking] = React.useState(false);
  return (
    <>
      <Button type="button" {...button} onClick={() => setAsking(true)} />
      <ConfirmDialog
        open={asking}
        onClose={() => setAsking(false)}
        title={title}
        confirmLabel={confirmLabel}
        pendingLabel={pendingLabel}
        destructive
        confirm={confirm}
      >
        <p>{question}</p>
      </ConfirmDialog>
    </>
  );
}
