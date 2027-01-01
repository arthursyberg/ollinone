import assert from "node:assert/strict";
import { test } from "node:test";

import { connectionNotice } from "./connection.ts";

const since = "2027-01-01T10:00:00Z";

test("nothing to tell while the Hub is online or has not said", () => {
  assert.equal(connectionNotice(null, true), null);
  assert.equal(connectionNotice({ online: true, since }, true), null);
});

test("an outage says what still works, and only Admins hear of the Shop and backups", () => {
  const user = connectionNotice({ online: false, since }, false)!;
  assert.match(user.text, /Apps still work at home/);
  assert.doesNotMatch(user.text, /Shop|backup/);
  assert.match(connectionNotice({ online: false, since }, true)!.text, /Shop and backups to a bucket wait/);
});
