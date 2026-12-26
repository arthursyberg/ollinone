import { ArrowRight, type LucideIcon, Search } from "lucide-react";
import * as React from "react";
import { useNavigate } from "react-router";

import { AppIcon } from "@/components/app-icon";
import { useFix } from "@/components/problem-card";
import { Alert } from "@/components/ui/alert";
import { Working } from "@/components/working";
import { useHubApps } from "@/hub-apps";
import { appTone, type Fix } from "@/lib/attention";
import { type Command, matching } from "@/lib/palette";
import { sections } from "@/lib/sections";
import { useAction } from "@/lib/use-action";
import { cn } from "@/lib/utils";
import { useSession, useUser } from "@/session";

interface Line extends Command {
  icon: LucideIcon | React.ReactElement;
  /** go leads somewhere, or run does something and says how it went. */
  go?: () => void;
  run?: { doing: string; fix: Fix };
}

const PaletteContext = React.createContext<() => void>(() => {});

/** usePalette opens the palette. */
export const usePalette = () => React.useContext(PaletteContext);

/** PaletteProvider holds the palette, which Ctrl+K, or ⌘K on a Mac, opens from any screen. */
export function PaletteProvider({ children }: { children: React.ReactNode }) {
  const [open, setOpen] = React.useState(false);
  const restoreFocus = React.useRef(true);
  const show = React.useCallback(() => {
    restoreFocus.current = true;
    setOpen(true);
  }, []);
  const hide = React.useCallback((returnFocus = true) => {
    restoreFocus.current = returnFocus;
    setOpen(false);
  }, []);
  React.useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key.toLowerCase() !== "k" || !(e.metaKey || e.ctrlKey) || e.altKey || e.shiftKey) return;
      // Another dialog asks something first.
      if (document.querySelector("dialog[open]:not([data-palette])")) return;
      e.preventDefault();
      setOpen((o) => !o);
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);
  return (
    <PaletteContext.Provider value={show}>
      {children}
      <Palette open={open} restoreFocus={restoreFocus} onClose={hide} />
    </PaletteContext.Provider>
  );
}

/** useLines is everything the signed-in User can go to or do from the palette. */
function useLines(): Line[] {
  const user = useUser();
  const { mine, all, statuses } = useHubApps();
  const { signOut } = useSession();
  const navigate = useNavigate();
  return React.useMemo(() => {
    const apps = mine.state === "loaded" ? mine.data : [];
    const manages = user.role === "admin" && user.secondFactor;
    const iconOf = (a: { id: string; name: string; icon: string }) => (
      <AppIcon name={a.name} src={a.icon} tone={appTone(statuses.get(a.id))} className="size-9" />
    );
    const lines: Line[] = apps.map((a) => ({
      id: `open/${a.id}`,
      label: a.name,
      detail: "Open App",
      icon: iconOf(a),
      go: () => location.assign(a.url),
    }));
    if (manages) {
      lines.push(...sections.map((s) => ({ id: s.to, label: s.label, detail: s.detail, words: s.words, icon: s.icon, go: () => navigate(s.to) })));
      lines.push({
        id: "back-up",
        label: "Back up now",
        detail: "Every App and the Hub itself",
        icon: ArrowRight,
        run: { doing: "Backing everything up. This can take a few minutes.", fix: { do: "back-up" } },
      });
      for (const a of all) {
        lines.push({
          id: `manage/${a.id}`,
          label: `Manage ${a.name}`,
          detail: "Health, logs, updates, Uninstall",
          icon: iconOf(a),
          go: () => navigate(`/settings/apps/${encodeURIComponent(a.id)}`),
        });
        if (statuses.get(a.id)?.state !== "stopped")
          lines.push({
            id: `restart/${a.id}`,
            label: `Restart ${a.name}`,
            icon: iconOf(a),
            run: { doing: `Restarting ${a.name}…`, fix: { do: "restart", appId: a.id } },
          });
      }
    }
    lines.push(
      { id: "/security", label: "Password and sign-in", detail: "Two-factor, browsers", words: "account security", icon: ArrowRight, go: () => navigate("/security") },
      { id: "sign-out", label: "Sign out", icon: ArrowRight, go: () => void signOut().then(() => navigate("/sign-in", { replace: true })) },
    );
    return lines;
  }, [user, mine, all, statuses, navigate, signOut]);
}

/**
 * Palette finds an App, a screen or something to do by typing. It is the
 * browser's own modal <dialog>, as Dialog is, holding a combobox: the
 * keyboard stays in the field, and the arrows move through the list.
 */
function Palette({
  open,
  restoreFocus,
  onClose,
}: {
  open: boolean;
  restoreFocus: React.RefObject<boolean>;
  onClose: (returnFocus?: boolean) => void;
}) {
  const ref = React.useRef<HTMLDialogElement>(null);
  const returnTo = React.useRef<HTMLElement | null>(null);
  React.useLayoutEffect(() => {
    const d = ref.current;
    if (!d) return;
    if (open && !d.open) {
      returnTo.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
      d.showModal();
    } else if (!open && d.open) {
      d.close();
      const target = returnTo.current;
      returnTo.current = null;
      if (restoreFocus.current && target?.isConnected) target.focus();
    }
  }, [open, restoreFocus]);
  return (
    <dialog
      ref={ref}
      data-palette
      aria-label="Find or do anything"
      onCancel={(e) => {
        e.preventDefault();
        onClose();
      }}
      onClose={() => open && onClose()}
      onMouseDown={(e) => e.target === e.currentTarget && onClose()}
      className="fixed inset-x-0 top-3 mx-auto flex max-h-[calc(100dvh-1.5rem)] w-[calc(100%-1.5rem)] max-w-xl flex-col overflow-hidden rounded-[28px] bg-popover p-0 text-popover-foreground shadow-soft backdrop:bg-black/50 sm:top-[12vh] sm:max-h-[calc(88dvh-1rem)]"
    >
      {open && <PaletteBody onClose={onClose} />}
    </dialog>
  );
}

function PaletteBody({ onClose }: { onClose: (returnFocus?: boolean) => void }) {
  const lines = useLines();
  const fix = useFix();
  const id = React.useId();
  const [typed, setTyped] = React.useState("");
  const [at, setAt] = React.useState(0);
  const [doing, setDoing] = React.useState("");
  const [said, setSaid] = React.useState("");
  const list = React.useRef<HTMLUListElement>(null);
  const inputRef = React.useRef<HTMLInputElement>(null);
  React.useEffect(() => {
    inputRef.current?.focus();
  }, []);
  const shown = matching(lines, typed);
  const chosen = Math.min(at, shown.length - 1);
  React.useEffect(() => {
    list.current?.children[chosen]?.scrollIntoView({ block: "nearest" });
  }, [chosen, typed]);
  const action = useAction(async (line: Line) => {
    setSaid("");
    setDoing(line.run!.doing);
    setSaid(await fix(line.run!.fix));
  });
  const pick = (line: Line | undefined) => {
    if (!line || action.pending) return;
    if (line.run) return void action.run(line);
    onClose(false);
    line.go?.();
  };
  const move = (to: number) => shown.length > 0 && setAt((to + shown.length) % shown.length);
  return (
    <>
      <div className="flex shrink-0 items-center gap-3 border-b-2 border-border px-5">
        <Search className="size-5 shrink-0 text-muted-foreground" aria-hidden="true" />
        <input
          ref={inputRef}
          role="combobox"
          aria-label="Find or do anything"
          aria-expanded="true"
          aria-controls={`${id}-list`}
          aria-activedescendant={chosen >= 0 ? `${id}-${chosen}` : undefined}
          aria-autocomplete="list"
          autoComplete="off"
          spellCheck={false}
          placeholder="Find or do anything"
          value={typed}
          onChange={(e) => {
            setTyped(e.target.value);
            setAt(0);
          }}
          onKeyDown={(e) => {
            // Enter that picks a word in an input method is not ours.
            if (e.nativeEvent.isComposing) return;
            if (e.key === "ArrowDown") move(chosen + 1);
            else if (e.key === "ArrowUp") move(chosen - 1);
            else if (e.key === "Enter") pick(shown[chosen]);
            else return;
            e.preventDefault();
          }}
          className="h-16 min-w-0 flex-1 rounded-xl bg-transparent px-2 text-lg font-medium focus-inset placeholder:text-muted-foreground"
        />
        <button type="button" onClick={() => onClose()} className="min-h-9 cursor-pointer rounded-full bg-secondary px-3 text-sm font-semibold hover:bg-secondary-hover">
          Close
        </button>
      </div>
      {(action.pending || said || action.error) && (
        <div className="px-3 pt-3">
          {action.pending ? <Working>{doing}</Working> : action.error ? <Alert variant="destructive">{action.error}</Alert> : <Alert>{said}</Alert>}
        </div>
      )}
      <ul ref={list} id={`${id}-list`} role="listbox" aria-label="Results" className="min-h-0 max-h-[26rem] flex-1 overflow-y-auto p-2 [scrollbar-width:thin]">
        {shown.map((line, i) => (
          <li
            key={line.id}
            id={`${id}-${i}`}
            role="option"
            aria-selected={i === chosen}
            onMouseMove={() => i !== chosen && setAt(i)}
            onClick={() => pick(line)}
            className={cn("flex min-h-13 cursor-pointer items-center gap-3 rounded-[20px] px-3 py-1.5", i === chosen && "bg-secondary-hover")}
          >
            {React.isValidElement(line.icon) ? line.icon : <LineIcon icon={line.icon as LucideIcon} />}
            <span className="min-w-0 flex-1">
              <span className="block truncate font-semibold">{line.label}</span>
              {line.detail && <span className="block truncate text-sm text-muted-foreground">{line.detail}</span>}
            </span>
          </li>
        ))}
      </ul>
      {shown.length === 0 && (
        <p className="px-5 pt-1 pb-6 text-muted-foreground" role="status">
          Nothing matches “{typed.trim()}”.
        </p>
      )}
    </>
  );
}

function LineIcon({ icon: Icon }: { icon: LucideIcon }) {
  return (
    <span className="flex size-9 shrink-0 items-center justify-center rounded-full bg-secondary">
      <Icon className="size-4.5" aria-hidden="true" />
    </span>
  );
}
