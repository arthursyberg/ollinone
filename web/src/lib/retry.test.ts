import assert from "node:assert/strict";
import { test } from "node:test";

import { retryTransient } from "./retry.ts";

test("returns immediately on success without sleeping", async () => {
  let calls = 0;
  let slept = 0;
  const got = await retryTransient(
    async () => {
      calls++;
      return "ok";
    },
    {
      delaysMs: [100, 300],
      sleep: async () => {
        slept++;
      },
    },
  );
  assert.equal(got, "ok");
  assert.equal(calls, 1);
  assert.equal(slept, 0);
});

test("retries brief TypeError network transitions before failing", async () => {
  let calls = 0;
  const waited: number[] = [];
  const got = await retryTransient(
    async () => {
      calls++;
      if (calls < 3) throw new TypeError("Failed to fetch");
      return "recovered";
    },
    {
      delaysMs: [250, 750],
      sleep: async (ms) => {
        waited.push(ms);
      },
    },
  );
  assert.equal(got, "recovered");
  assert.equal(calls, 3);
  assert.deepEqual(waited, [250, 750]);
});

test("does not retry HTTP or application errors", async () => {
  let calls = 0;
  await assert.rejects(
    retryTransient(
      async () => {
        calls++;
        throw new Error("HTTP 401");
      },
      {
        delaysMs: [250, 750],
        sleep: async () => {
          throw new Error("should not sleep");
        },
      },
    ),
    /HTTP 401/,
  );
  assert.equal(calls, 1);
});

test("rethrows the network error after all retries fail", async () => {
  let calls = 0;
  const waited: number[] = [];
  await assert.rejects(
    retryTransient(
      async () => {
        calls++;
        throw new TypeError("NetworkError");
      },
      {
        delaysMs: [250, 750],
        sleep: async (ms) => {
          waited.push(ms);
        },
      },
    ),
    TypeError,
  );
  assert.equal(calls, 3);
  assert.deepEqual(waited, [250, 750]);
});
