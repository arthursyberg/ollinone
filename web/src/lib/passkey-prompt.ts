import { api, type Passkey, type User } from "@/api";
import { creationOptions, credentialJSON, deviceName, passkeyError, requestOptions } from "@/lib/passkey";

/** passkeysWork is whether this browser can use Passkeys at this address. */
export function passkeysWork(): boolean {
  return window.isSecureContext && typeof window.PublicKeyCredential === "function";
}

/** askBrowser runs the browser's own Passkey prompt. */
async function askBrowser(prompt: () => Promise<Credential | null>): Promise<unknown> {
  try {
    const credential = await prompt();
    if (!credential) throw new DOMException("", "NotAllowedError");
    return credentialJSON(credential as PublicKeyCredential);
  } catch (err) {
    const message = passkeyError(err);
    throw message ? new Error(message) : err;
  }
}

/** registerPasskey makes a Passkey on this device for the signed-in User. */
export async function registerPasskey(acceptTemporaryDomain: boolean): Promise<Passkey> {
  const { challenge, options } = await api.startPasskey(acceptTemporaryDomain);
  const credential = await askBrowser(() => navigator.credentials.create(creationOptions(options)));
  return api.finishPasskey({ challenge, credential, name: deviceName(navigator.userAgent) });
}

/** signInWithPasskey signs in whoever's Passkey the browser offers. */
export async function signInWithPasskey(): Promise<User> {
  const { challenge, options } = await api.startPasskeySignIn();
  const credential = await askBrowser(() => navigator.credentials.get(requestOptions(options)));
  return (await api.passkeySignIn({ challenge, credential })).user;
}
