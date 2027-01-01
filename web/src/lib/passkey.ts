// What a Passkey needs between the Hub's JSON and the browser's WebAuthn
// API, which takes and gives binary values. No imports, so `node --test`
// runs it as it is.

/** fromBase64url decodes the Hub's base64url into the bytes the browser takes. */
export function fromBase64url(s: string): Uint8Array<ArrayBuffer> {
  const binary = atob(s.replace(/-/g, "+").replace(/_/g, "/"));
  return Uint8Array.from(binary, (c) => c.charCodeAt(0));
}

/** toBase64url encodes the browser's bytes for the Hub, unpadded. */
export function toBase64url(b: ArrayBuffer): string {
  let binary = "";
  for (const byte of new Uint8Array(b)) binary += String.fromCharCode(byte);
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

type JSONDescriptor = { id: string; type: "public-key"; transports?: AuthenticatorTransport[] };

/** The options for a new Passkey as the Hub sends them. */
export type CreationJSON = {
  publicKey: Omit<PublicKeyCredentialCreationOptions, "challenge" | "user" | "excludeCredentials"> & {
    challenge: string;
    user: { id: string; name: string; displayName: string };
    excludeCredentials?: JSONDescriptor[];
  };
};

/** The options for signing in with a Passkey as the Hub sends them. */
export type RequestJSON = {
  publicKey: Omit<PublicKeyCredentialRequestOptions, "challenge" | "allowCredentials"> & { challenge: string };
};

export function creationOptions({ publicKey: o }: CreationJSON): CredentialCreationOptions {
  return {
    publicKey: {
      ...o,
      challenge: fromBase64url(o.challenge),
      user: { ...o.user, id: fromBase64url(o.user.id) },
      excludeCredentials: (o.excludeCredentials ?? []).map((c) => ({ ...c, id: fromBase64url(c.id) })),
    },
  };
}

export function requestOptions({ publicKey: o }: RequestJSON): CredentialRequestOptions {
  return { publicKey: { ...o, challenge: fromBase64url(o.challenge) } };
}

/** credentialJSON is the browser's answer as the Hub reads it. */
export function credentialJSON(c: PublicKeyCredential): unknown {
  const common = { id: c.id, rawId: toBase64url(c.rawId), type: c.type, clientExtensionResults: c.getClientExtensionResults() };
  const clientDataJSON = toBase64url(c.response.clientDataJSON);
  if ("attestationObject" in c.response) {
    const r = c.response as AuthenticatorAttestationResponse;
    return {
      ...common,
      response: { clientDataJSON, attestationObject: toBase64url(r.attestationObject), transports: r.getTransports?.() ?? [] },
    };
  }
  const r = c.response as AuthenticatorAssertionResponse;
  return {
    ...common,
    response: {
      clientDataJSON,
      authenticatorData: toBase64url(r.authenticatorData),
      signature: toBase64url(r.signature),
      userHandle: r.userHandle ? toBase64url(r.userHandle) : undefined,
    },
  };
}

/** passkeyError is what to tell the User when the browser gave no Passkey, or null for any other error. */
export function passkeyError(err: unknown): string | null {
  const name = err instanceof Error ? err.name : "";
  if (name === "NotAllowedError" || name === "AbortError") return "No Passkey was used. Try again when you are ready.";
  if (name === "InvalidStateError") return "This device already has a Passkey for this Hub.";
  if (name === "SecurityError") return "This browser does not allow Passkeys at this address.";
  if (name === "NotSupportedError") return "This device cannot make a Passkey. Use an authenticator app instead.";
  return null;
}

/** deviceName names a new Passkey after the device it is made on. */
export function deviceName(userAgent: string): string {
  const devices: [RegExp, string][] = [
    [/iPhone/, "iPhone"],
    [/iPad/, "iPad"],
    [/Android/, "Android device"],
    [/CrOS/, "Chromebook"],
    [/Macintosh/, "Mac"],
    [/Windows/, "Windows computer"],
    [/Linux/, "Linux computer"],
  ];
  return devices.find(([pattern]) => pattern.test(userAgent))?.[1] ?? "Passkey";
}
