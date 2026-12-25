// Run with `npm test` (node --test): which phone "Connect phone" says has
// just connected, and which Apps Home offers to put on a phone.
import assert from "node:assert/strict";
import { test } from "node:test";

import type { Device } from "../api.ts";
import { newPhone, withoutPhone } from "./phones.ts";

const phone = (id: number): Device => ({
  id,
  appId: "fyi.ollinone.helpwiki",
  appName: "Help Wiki",
  name: `Phone ${id}`,
  connectedAt: "2026-12-10T12:00:00Z",
  lastSeenAt: "2026-12-10T12:00:00Z",
});

test("a phone that was not there when the page opened has just connected", () => {
  assert.equal(newPhone(new Set([1]), [phone(2), phone(1)])?.name, "Phone 2");
});

test("phones connected before, or disconnected since, are no news", () => {
  assert.equal(newPhone(new Set([1, 2]), [phone(2)]), undefined);
  assert.equal(newPhone(new Set(), []), undefined);
});

test("of two phones connected since, the last one is the news", () => {
  assert.equal(newPhone(new Set([1]), [phone(2), phone(3), phone(1)])?.name, "Phone 3");
});

test("only Apps with a phone app that is on none of the User's phones are offered", () => {
  const pairing = { hub: "https://hub.example.com", uri: "ollinone://pair" };
  const apps = [
    { id: "fyi.ollinone.helpwiki", pairing },
    { id: "fyi.ollinone.calendar", pairing },
    { id: "fyi.ollinone.files", pairing: null },
  ];
  assert.deepEqual(withoutPhone(apps, [phone(1)]).map((a) => a.id), ["fyi.ollinone.calendar"]);
  assert.deepEqual(withoutPhone(apps, []).map((a) => a.id), ["fyi.ollinone.helpwiki", "fyi.ollinone.calendar"]);
});
