// Which screen of first-run setup a browser sees, worked out from what the
// Hub says. No imports but types, so `node --test` runs it as it is.
import type { SetupStatus } from "../api";

export type SetupScreen =
  | "not-home"
  | "token"
  | "domain"
  | "routes"
  | "reachable"
  | "trust"
  | "admin"
  | "restoring"
  | "ssh"
  | "sign-in"
  | "home";

/** setupScreen is the screen for a browser the Hub told status, signed in or not. */
export function setupScreen(status: SetupStatus, signedIn: boolean): SetupScreen {
  if (status.open) {
    if (!status.homeNetwork || !["local", "core"].includes(status.door)) return "not-home";
    if (status.door === "core") return "trust";
  }
  if (status.restore?.state === "restoring") return "restoring";
  if (!status.open) {
    if (!signedIn) return "sign-in";
    return status.sshKeyStep ? "ssh" : "home";
  }
  if (status.step === "tunnel") return "token";
  if (status.step === "domain") return "domain";
  if (status.step === "verify") return "routes";
  if (status.claimed) return "admin";
  return status.domain ? "reachable" : "token";
}
