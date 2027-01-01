import assert from "node:assert/strict";
import { test } from "node:test";

import { ago, needsList, whenDay } from "./format.ts";

const now = Date.parse("2026-12-24T12:00:00Z");

test("ago counts in the largest whole unit", () => {
  assert.equal(ago("2026-12-24T11:59:30Z", now), "just now");
  assert.equal(ago("2026-12-24T12:00:30Z", now), "just now");
  assert.equal(ago("2026-12-24T11:59:00Z", now), "1 minute ago");
  assert.equal(ago("2026-12-24T03:00:00Z", now), "9 hours ago");
  assert.equal(ago("2026-12-22T11:00:00Z", now), "2 days ago");
});

test("ago is the day itself from a week on", () => {
  assert.equal(ago("2026-12-10T12:00:00Z", now), whenDay("2026-12-10T12:00:00Z"));
});

test("needsList names the PostgreSQL major an App declares", () => {
  const databases = [
    { name: "main", engine: "postgres", version: "16" },
    { name: "log", engine: "postgres" },
    { name: "cache", engine: "redis", version: "9" },
  ];
  assert.deepEqual(needsList({ databases, storage: [], secrets: [] }), [
    "PostgreSQL 16 database “main”",
    "PostgreSQL database “log”",
    "Redis database “cache”",
  ]);
});

test("needsList says what a database needs beyond a shared PostgreSQL", () => {
  const databases = [
    { name: "main", engine: "postgres", isolated: true, extensions: ["vector", "pg_trgm"] },
    { name: "log", engine: "postgres", extensions: ["citext"] },
  ];
  assert.deepEqual(needsList({ databases, storage: [], secrets: [] }), [
    "PostgreSQL database “main” on an instance of its own with vector, pg_trgm",
    "PostgreSQL database “log” with citext",
  ]);
});
