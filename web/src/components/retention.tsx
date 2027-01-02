import * as React from "react";

import { api, type AppRetention, type Destination, type RetentionLevel } from "@/api";
import { Alert } from "@/components/ui/alert";
import { Card } from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import { Select } from "@/components/ui/select";
import { levelNames, retentionText } from "@/lib/retention";
import { useAction } from "@/lib/use-action";

/** RetentionList shows how long each Backup Destination keeps each App's backups, and changes it. */
export function RetentionList({
  retention,
  destinations,
  names,
  reload,
}: {
  retention: AppRetention[];
  destinations: Destination[];
  names: Map<string, string>;
  reload: () => Promise<void>;
}) {
  const apps = [...new Set(retention.map((r) => r.app))];
  if (apps.length === 0) return <p className="text-muted-foreground">No App has data yet.</p>;
  return (
    <Card className="overflow-hidden">
      <ul className="divide-y divide-border">
        {apps.map((app) => (
          <li key={app}>
            <details className="px-4 py-3">
              <summary className="min-h-11 cursor-pointer content-center font-semibold break-words">{names.get(app) ?? app}</summary>
              <ul className="flex flex-col gap-5 pt-2 pb-1">
                {retention
                  .filter((r) => r.app === app)
                  .map((r) => (
                    <RetentionItem
                      key={r.destination}
                      r={r}
                      place={destinations.find((d) => d.name === r.destination)?.description ?? r.destination}
                      reload={reload}
                    />
                  ))}
              </ul>
            </details>
          </li>
        ))}
      </ul>
    </Card>
  );
}

function RetentionItem({ r, place, reload }: { r: AppRetention; place: string; reload: () => Promise<void> }) {
  const id = React.useId();
  const save = useAction(async (change: Partial<Pick<AppRetention, "data" | "media">>) => {
    await api.setRetention(r.app, r.destination, { data: r.data, media: r.media, ...change });
    await reload();
  });
  const hasMedia = r.items.some((i) => i.class === "media" || i.class === "cache");
  const choose = (which: "data" | "media", label: string, levels: RetentionLevel[]) => (
    <div className="flex min-w-0 flex-1 flex-col gap-2">
      <Label htmlFor={`${id}-${which}`}>{label}</Label>
      <Select
        id={`${id}-${which}`}
        name={`${r.app} ${r.destination} ${which}`}
        value={r[which]}
        disabled={save.pending}
        onChange={(e) => void save.run({ [which]: e.target.value as RetentionLevel | "" })}
      >
        <option value="">As the App recommends</option>
        {levels.map((l) => (
          <option key={l} value={l}>
            {l === "exclude" ? "Leave out" : levelNames[l]}
          </option>
        ))}
      </Select>
    </div>
  );
  return (
    <li className="flex flex-col gap-2">
      <h3 className="font-semibold break-words first-letter:uppercase">{place}</h3>
      <div className="flex flex-col gap-3 sm:flex-row">
        {choose("data", "Databases, configuration and data", ["critical", "standard"])}
        {hasMedia && choose("media", "Media and caches", ["critical", "standard", "exclude"])}
      </div>
      <p className="text-sm break-words text-muted-foreground">{retentionText(r.items)}</p>
      {r.items.some((i) => i.level === "exclude") && (
        <p className="text-sm text-muted-foreground">
          New backups here leave these files out, so they cannot be restored from them. The last copy already here stays until
          another place has one as new.
        </p>
      )}
      {save.error && <Alert variant="destructive">{save.error}</Alert>}
    </li>
  );
}
