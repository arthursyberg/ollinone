// Which screen /app-sign-in shows, worked out from who is signed in and what
// the Hub says about the sign-in request. No imports but types, so
// `node --test` runs it as it is.
import type { AppSignInQuestion } from "../api";

/** AppSignInRequest is how far a sign-in that an App started has come. */
export type AppSignInRequest =
  | { state: "loading" }
  | { state: "failed"; message: string }
  /** Unknown, too old, already used, or started in another browser. */
  | { state: "expired" }
  /** refused is the User an Admin restricted out of the App, if the Hub said so. */
  | { state: "open"; question: AppSignInQuestion; refused?: string }
  /** The browser is on its way back to the App. */
  | { state: "approved"; question: AppSignInQuestion };

/**
 * AppSignInScreen is a screen of /app-sign-in, with what it shows:
 * "continue" sends the browser on to the App.
 */
export type AppSignInScreen =
  | { show: "loading" }
  | { show: "failed"; message: string }
  | { show: "expired" }
  | { show: "sign-in" | "continue"; question: AppSignInQuestion }
  | { show: "refused"; question: AppSignInQuestion; username: string };

/** appSignInScreen is the screen for a browser signed in as username, or null for signed out. */
export function appSignInScreen(request: AppSignInRequest, username: string | null): AppSignInScreen {
  switch (request.state) {
    case "loading":
    case "expired":
      return { show: request.state };
    case "failed":
      return { show: "failed", message: request.message };
    case "approved":
      return { show: "continue", question: request.question };
    case "open": {
      const { question } = request;
      if (username === null) return { show: "sign-in", question };
      if (request.refused === username) return { show: "refused", question, username };
      return { show: "continue", question };
    }
  }
}

/**
 * afterError is what becomes of a request when the Hub answers with an
 * error: it is over, or username, who tried to approve it, may not open the
 * App. null is for any other error, which leaves it to try again.
 */
export function afterError(request: AppSignInRequest, username: string | null, code: string): AppSignInRequest | null {
  if (code === "sign_in_request_invalid") return { state: "expired" };
  if (code === "app_not_allowed" && request.state === "open" && username !== null) return { ...request, refused: username };
  return null;
}
