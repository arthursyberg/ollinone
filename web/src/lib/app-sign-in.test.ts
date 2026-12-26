// Run with `npm test` (node --test): which screen the sign-in page shows a
// browser that an App sent to the Hub.
import assert from "node:assert/strict";
import { test } from "node:test";

import type { AppSignInQuestion } from "../api.ts";
import { afterError, appSignInScreen } from "./app-sign-in.ts";

const question: AppSignInQuestion = { appId: "fyi.ollinone.helpwiki", appName: "Help Wiki" };

test("whoever is signed in goes on to the App without a question", () => {
  assert.equal(appSignInScreen({ state: "open", question }, "ana").show, "continue");
});

test("whoever is not signed in signs in first", () => {
  assert.equal(appSignInScreen({ state: "open", question }, null).show, "sign-in");
});

test("a request that has expired or was used says so before anyone types a password", () => {
  assert.equal(appSignInScreen({ state: "expired" }, null).show, "expired");
  assert.equal(appSignInScreen({ state: "expired" }, "ana").show, "expired");
});

test("a User an Admin restricted out is told so, and another account goes on", () => {
  const request = { state: "open", question, refused: "bo" } as const;
  assert.equal(appSignInScreen(request, "bo").show, "refused");
  assert.equal(appSignInScreen(request, null).show, "sign-in");
  assert.equal(appSignInScreen(request, "ana").show, "continue");
});

test("a browser on its way back to the App stays on the same screen", () => {
  assert.equal(appSignInScreen({ state: "approved", question }, "ana").show, "continue");
});

test("the Hub's refusals say what became of the request", () => {
  const request = { state: "open", question } as const;
  assert.deepEqual(afterError(request, "bo", "sign_in_request_invalid"), { state: "expired" });
  assert.deepEqual(afterError(request, "bo", "app_not_allowed"), { ...request, refused: "bo" });
});

test("a request the Hub does not know is over before its question could be read", () => {
  assert.deepEqual(afterError({ state: "loading" }, null, "sign_in_request_invalid"), { state: "expired" });
});

test("a request stays as it was when the Hub could not answer", () => {
  assert.equal(afterError({ state: "open", question }, "bo", "internal"), null);
});
