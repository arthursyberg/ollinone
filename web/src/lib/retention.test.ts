import assert from "node:assert/strict";
import { test } from "node:test";

import { omittedText, retentionText } from "./retention.ts";

const name = (app: string) => (app === "org.example.photos" ? "Photos" : app);

test("how long an App's backups are kept reads as time, by what is kept alike", () => {
  const item = (n: string, itemClass: string, level: "critical" | "standard" | "exclude") => ({ name: n, class: itemClass, recommended: level, level });
  assert.equal(
    retentionText([item("main", "database", "critical"), item("settings", "configuration", "critical"), item("library", "media", "exclude")]),
    "12 months: main, settings. Left out: library.",
  );
  assert.equal(retentionText([item("main", "database", "standard")]), "4 weeks: main.");
  assert.equal(retentionText([]), "12 months: its secrets.");
});

test("an App restore says what the backup leaves out, and that it stays", () => {
  assert.equal(
    omittedText([
      { app: "org.example.photos", name: "library", class: "media", reason: "excluded" },
      { app: "org.example.photos", name: "thumbnails", reason: "expired" },
    ]),
    "This backup does not hold library (left out of backups) and thumbnails (no longer kept). What the App has of it now stays as it is.",
  );
});

test("a Hub Restore names each App, and says what will be missing", () => {
  assert.equal(
    omittedText(
      [
        { app: "org.example.photos", name: "library", class: "media", reason: "excluded" },
        { app: "org.example.notes", reason: "expired" },
      ],
      name,
    ),
    "This backup does not hold library of Photos (left out of backups) and all data of org.example.notes (no longer kept). The restored Hub will be without it.",
  );
});
