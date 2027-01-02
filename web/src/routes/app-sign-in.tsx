import { CloudOff, TimerOff, UserX } from "lucide-react";
import * as React from "react";
import { useSearchParams } from "react-router";

import { api, ApiError, type AppSignInQuestion } from "@/api";
import { FlowScreen, Loading } from "@/components/flow-screen";
import { Button } from "@/components/ui/button";
import { afterError, type AppSignInRequest, appSignInScreen } from "@/lib/app-sign-in";
import { SignIn } from "@/routes/sign-in";
import { errorText, useSession } from "@/session";

/**
 * AppSignInPage is /app-sign-in?request=…, where an App sends a User to sign
 * in. Once they are, the Hub sends them back to the App.
 */
export function AppSignInPage() {
  const [params] = useSearchParams();
  const id = params.get("request");
  if (!id) return <Expired />;
  return <AppSignIn key={id} id={id} />;
}

function AppSignIn({ id }: { id: string }) {
  const { session, signedIn, signOut } = useSession();
  const [request, setRequest] = React.useState<AppSignInRequest>({ state: "loading" });
  React.useEffect(() => {
    let cancelled = false;
    api
      .appSignInQuestion(id)
      .then((question) => !cancelled && setRequest({ state: "open", question }))
      .catch((err) => {
        if (cancelled) return;
        const next = err instanceof ApiError ? afterError({ state: "loading" }, null, err.code) : null;
        setRequest(next ?? { state: "failed", message: errorText(err) });
      });
    return () => {
      cancelled = true;
    };
  }, [id]);

  const username = session.state === "signed-in" ? session.user.username : null;

  const approve = async () => {
    if (request.state !== "open" || username === null) return;
    try {
      const { redirect } = await api.approveAppSignIn(id);
      setRequest({ state: "approved", question: request.question });
      location.replace(redirect);
    } catch (err) {
      if (!(err instanceof ApiError)) throw err;
      if (err.code === "not_signed_in") return signOut();
      const next = afterError(request, username, err.code);
      if (!next) throw err;
      setRequest(next);
    }
  };

  if (session.state === "loading") return <Loading />;
  if (session.state === "unreachable") return <NoAnswer message={session.message} />;
  const screen = appSignInScreen(request, username);
  switch (screen.show) {
    case "loading":
      return <Loading />;
    case "failed":
      return <NoAnswer message={screen.message} />;
    case "expired":
      return <Expired />;
    case "sign-in":
      return (
        <SignIn
          intro={screen.question.configuration ? `Sign in as Admin to configure ${screen.question.appName}.` : `Sign in to the Hub to continue to ${screen.question.appName}.`}
          onDone={signedIn}
        />
      );
    case "refused":
      return <Refused key="refused" question={screen.question} username={screen.username} />;
    case "continue":
      return <ContinueToApp question={screen.question} approve={approve} />;
  }
}

/** Refused says that an Admin restricted the User out of the App. */
function Refused({ question, username }: { question: AppSignInQuestion; username: string }) {
  return (
    <FlowScreen
      icon={UserX}
      title={`${username} cannot open ${question.appName}`}
      lede={question.configuration ? `Sign in as Admin to configure ${question.appName}.` : `Sign in with a personal User login that has access to ${question.appName}.`}
    >
      <div className="mt-auto pt-6">
        <GoToHub />
      </div>
    </FlowScreen>
  );
}

/** ContinueToApp answers an App's own sign-in request, and waits while the browser goes back to the App. */
function ContinueToApp({ question, approve }: { question: AppSignInQuestion; approve: () => Promise<void> }) {
  const [error, setError] = React.useState("");
  // The request is answered once, even when React runs the effect twice.
  const started = React.useRef(false);
  React.useEffect(() => {
    if (started.current) return;
    started.current = true;
    approve().catch((err) => setError(errorText(err)));
  });
  if (!error) return <Loading label={`Signing you in to ${question.appName}…`} />;
  return <NoAnswer message={error} />;
}

function Expired() {
  return (
    <FlowScreen
      icon={TimerOff}
      title="This sign-in is over"
      lede="It has expired or was already used. Go back to the app you came from and sign in again."
    >
      <div className="mt-auto pt-6">
        <GoToHub />
      </div>
    </FlowScreen>
  );
}

/** NoAnswer is for a Hub that did not answer. The request stays open for a while, so loading the page again may do. */
function NoAnswer({ message }: { message: string }) {
  return (
    <FlowScreen icon={CloudOff} title="Could not sign you in to the App" lede={message}>
      <Button type="button" size="lg" className="mt-auto w-full" onClick={() => location.reload()}>
        Try again
      </Button>
    </FlowScreen>
  );
}

function GoToHub() {
  return (
    <Button asChild size="lg" className="w-full">
      <a href="/">Go to the Hub</a>
    </Button>
  );
}
