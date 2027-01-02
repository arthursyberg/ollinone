// Run with `npm test` (node --test): Passkeys between the Hub's JSON and
// the browser's binary values.
import assert from "node:assert/strict";
import { test } from "node:test";

import { creationOptions, credentialJSON, deviceName, fromBase64url, passkeyError, toBase64url } from "./passkey.ts";

test("base64url keeps every byte and uses no character a URL changes", () => {
  assert.equal(toBase64url(new Uint8Array([0xfb, 0xff, 0xfe]).buffer), "-__-");
  assert.equal(toBase64url(new Uint8Array([1]).buffer), "AQ");
  assert.deepEqual([...fromBase64url("-__-")], [0xfb, 0xff, 0xfe]);
  assert.deepEqual([...fromBase64url("AQ")], [1]);
});

test("a new Passkey's options reach the browser as bytes", () => {
  const { publicKey } = creationOptions({
    publicKey: {
      rp: { id: "hub.example.com", name: "OllinOne" },
      pubKeyCredParams: [{ type: "public-key", alg: -7 }],
      challenge: "AQ",
      user: { id: "Ag", name: "bo", displayName: "bo" },
      excludeCredentials: [{ id: "Aw", type: "public-key" }],
    },
  });
  assert.deepEqual(new Uint8Array(publicKey!.challenge as ArrayBuffer), new Uint8Array([1]));
  assert.deepEqual(new Uint8Array(publicKey!.user.id as ArrayBuffer), new Uint8Array([2]));
  assert.deepEqual(new Uint8Array(publicKey!.excludeCredentials![0].id as ArrayBuffer), new Uint8Array([3]));
  assert.equal(publicKey!.rp.id, "hub.example.com");
});

test("a sign-in answer carries who the Passkey belongs to", () => {
  const b = (n: number) => new Uint8Array([n]).buffer;
  const answer = credentialJSON({
    id: "AQ",
    rawId: b(1),
    type: "public-key",
    getClientExtensionResults: () => ({}),
    response: { clientDataJSON: b(2), authenticatorData: b(3), signature: b(4), userHandle: b(5) },
  } as unknown as PublicKeyCredential);
  assert.deepEqual(answer, {
    id: "AQ",
    rawId: "AQ",
    type: "public-key",
    clientExtensionResults: {},
    response: { clientDataJSON: "Ag", authenticatorData: "Aw", signature: "BA", userHandle: "BQ" },
  });
});

test("closing the browser's prompt is explained, and other errors are left alone", () => {
  assert.match(passkeyError(new DOMException("", "NotAllowedError"))!, /No Passkey was used/);
  assert.equal(passkeyError(new Error("the Hub said no")), null);
});

test("a Passkey is named after its device", () => {
  assert.equal(deviceName("Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X)"), "iPhone");
  assert.equal(deviceName("Mozilla/5.0 (Linux; Android 15)"), "Android device");
  assert.equal(deviceName("something else"), "Passkey");
});
