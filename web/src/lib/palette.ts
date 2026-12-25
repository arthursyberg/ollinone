// Finding something to do by typing, apart from React so it can be tested
// on its own.

/** Command is one line of the palette. */
export interface Command {
  id: string;
  label: string;
  /** detail says more, and is searched too. */
  detail?: string;
  /** words are searched but not shown. */
  words?: string;
}

/**
 * matching is the commands that have every typed word at the start of one of
 * their own, those whose label starts with what was typed first.
 */
export function matching<C extends Command>(commands: C[], typed: string): C[] {
  const query = typed.trim().toLowerCase();
  if (!query) return commands;
  const wanted = query.split(/\s+/);
  const found = commands.filter((c) => {
    const has = `${c.label} ${c.detail ?? ""} ${c.words ?? ""}`.toLowerCase().split(/[^\p{L}\p{N}]+/u);
    return wanted.every((w) => has.some((h) => h.startsWith(w)));
  });
  const first = (c: C) => (c.label.toLowerCase().startsWith(query) ? 0 : 1);
  return found.sort((a, b) => first(a) - first(b));
}
