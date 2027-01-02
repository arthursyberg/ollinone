import { Fingerprint, LifeBuoy, LogIn, ShieldCheck, Smartphone } from "lucide-react";
import * as React from "react";
import { Link, Navigate, useNavigate, useSearchParams } from "react-router";

import { api, ApiError, type RecoveryKit, type SignInRequest, type User } from "@/api";
import { ConfirmNewCode } from "@/components/confirm-new-code";
import { FlowScreen, Loading } from "@/components/flow-screen";
import { FormFooter } from "@/components/form-footer";
import { RecoveryKitSheet } from "@/components/recovery-kit-sheet";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { passkeysWork, signInWithPasskey } from "@/lib/passkey-prompt";
import { useAction } from "@/lib/use-action";
import { useSession } from "@/session";

type Step =
  | { step: "password" }
  | { step: "code"; req: SignInRequest }
  | { step: "blocked"; req: SignInRequest; message: string }
  | { step: "recovery"; req: SignInRequest; from: Step }
  | { step: "new-code"; kit: NewRecoveryCode; kitToken: string; user: User };

type NewRecoveryCode = RecoveryKit & { recoveryCode: string };

// What the Hub answers to a right password when there is no authenticator
// code to ask for.
const blocked = ["passkey_required", "sign_in_link_required", "recovery_code_required"];

/**
 * SignIn signs a User in with a Passkey, or with their password and a
 * second step: their authenticator app, the sign-in link they opened, or
 * the Recovery Kit's code for an Admin who has neither. onDone gets the
 * signed-in User.
 */
export function SignIn({ intro, link, onDone }: { intro?: React.ReactNode; link?: string; onDone: (user: User) => void }) {
  const [step, setStep] = React.useState<Step>({ step: "password" });
  switch (step.step) {
    case "password":
      return (
        <PasswordStep
          intro={intro}
          link={link}
          onDone={onDone}
          onSecondFactor={(req) => setStep({ step: "code", req })}
          onBlocked={(req, message) => setStep({ step: "blocked", req, message })}
        />
      );
    case "code":
      return (
        <CodeStep
          req={step.req}
          onDone={onDone}
          onBack={() => setStep({ step: "password" })}
          onLost={() => setStep({ step: "recovery", req: step.req, from: step })}
        />
      );
    case "blocked":
      return (
        <BlockedStep
          message={step.message}
          onDone={onDone}
          onBack={() => setStep({ step: "password" })}
          onRecover={() => setStep({ step: "recovery", req: step.req, from: step })}
        />
      );
    case "recovery":
      return (
        <RecoveryStep
          req={step.req}
          onBack={() => setStep(step.from)}
          onDone={(signed) =>
            signed.recoveryKit && signed.kitToken
              ? setStep({ step: "new-code", kit: signed.recoveryKit, kitToken: signed.kitToken, user: signed.user })
              : onDone(signed.user)
          }
        />
      );
    case "new-code":
      return <NewCodeStep kit={step.kit} kitToken={step.kitToken} onDone={() => onDone(step.user)} />;
  }
}

/** PasskeyButton signs in whoever's Passkey the browser offers. */
function PasskeyButton({ onDone }: { onDone: (user: User) => void }) {
  const action = useAction(async () => onDone(await signInWithPasskey()));
  return (
    <div className="flex flex-col gap-2">
      <Button type="button" variant="secondary" size="lg" className="w-full" disabled={action.pending} onClick={() => void action.run()}>
        <Fingerprint aria-hidden="true" />
        {action.pending ? "Waiting for your device…" : "Sign in with a Passkey"}
      </Button>
      {action.error && <Alert variant="destructive">{action.error}</Alert>}
    </div>
  );
}

function PasswordStep({
  intro,
  link,
  onDone,
  onSecondFactor,
  onBlocked,
}: {
  intro?: React.ReactNode;
  link?: string;
  onDone: (user: User) => void;
  onSecondFactor: (req: SignInRequest) => void;
  onBlocked: (req: SignInRequest, message: string) => void;
}) {
  const action = useAction(async (req: SignInRequest) => {
    try {
      onDone((await api.signIn(req)).user);
    } catch (err) {
      if (err instanceof ApiError && err.code === "second_factor_required") return onSecondFactor(req);
      if (err instanceof ApiError && blocked.includes(err.code)) return onBlocked(req, err.message);
      throw err;
    }
  });
  return (
    <FlowScreen icon={LogIn} kicker="Welcome back" title="Sign in to your Hub" lede={intro}>
      {!link && passkeysWork() && (
        <div className="mb-5 flex flex-col gap-4">
          <PasskeyButton onDone={onDone} />
          <p className="text-center text-sm text-muted-foreground">or use your password</p>
        </div>
      )}
      <form
        className="flex flex-1 flex-col"
        onSubmit={(e) => {
          e.preventDefault();
          const d = new FormData(e.currentTarget);
          void action.run({ username: String(d.get("username")), password: String(d.get("password")), link });
        }}
      >
        <div className="flex flex-col gap-3">
          <Label htmlFor="username">Username</Label>
          <Input id="username" name="username" autoComplete="username" autoCapitalize="none" required autoFocus />
          <Label htmlFor="password" className="mt-2">
            Password
          </Label>
          <Input id="password" name="password" type="password" autoComplete="current-password" required />
          <Button asChild variant="link" className="mt-1 self-start px-0 text-left">
            <Link to="/recover">Admin locked out? Use the Recovery Kit</Link>
          </Button>
        </div>
        <FormFooter error={action.error} pending={action.pending} label="Sign in" pendingLabel="Signing in…" />
      </form>
    </FlowScreen>
  );
}

/** BlockedStep is for a right password that is not enough here: message says how to go on. */
function BlockedStep({
  message,
  onDone,
  onBack,
  onRecover,
}: {
  message: string;
  onDone: (user: User) => void;
  onBack: () => void;
  onRecover: () => void;
}) {
  return (
    <FlowScreen icon={ShieldCheck} kicker="Almost there" title="One more step is needed" lede={message}>
      <div className="mt-auto flex flex-col gap-2 pt-6">
        {passkeysWork() && <PasskeyButton onDone={onDone} />}
        <Button type="button" variant="outline" size="lg" className="w-full" onClick={onRecover}>
          <LifeBuoy aria-hidden="true" />
          Admin: use the Recovery Kit
        </Button>
        <Button type="button" variant="ghost" size="lg" className="w-full" onClick={onBack}>
          Back
        </Button>
      </div>
    </FlowScreen>
  );
}

function CodeStep({
  req,
  onDone,
  onBack,
  onLost,
}: {
  req: SignInRequest;
  onDone: (user: User) => void;
  onBack: () => void;
  onLost: () => void;
}) {
  const action = useAction(async (code: string) => {
    onDone((await api.signIn({ ...req, code })).user);
  });
  return (
    <FlowScreen
      icon={Smartphone}
      kicker="Two-factor sign-in"
      title="One more step"
      lede="Type the six-digit code your authenticator app shows for this Hub."
    >
      <form
        className="flex flex-1 flex-col"
        onSubmit={(e) => {
          e.preventDefault();
          void action.run(String(new FormData(e.currentTarget).get("code")).replace(/\s/g, ""));
        }}
      >
        <div className="flex flex-col gap-3">
          <Label htmlFor="code">Code from your authenticator app</Label>
          <Input
            id="code"
            name="code"
            inputMode="numeric"
            autoComplete="one-time-code"
            pattern="[0-9 ]*"
            required
            autoFocus
            className="text-center font-mono text-2xl tracking-[0.3em]"
          />
          <Button
            type="button"
            variant="link"
            className="mt-1 self-start px-0 text-left"
            onClick={onLost}
          >
            Lost your authenticator? Admins can use the Recovery Kit
          </Button>
          <p className="text-sm text-muted-foreground">Everyone else can ask the Admin to reset how they sign in.</p>
        </div>
        <FormFooter error={action.error} pending={action.pending} label="Sign in" pendingLabel="Signing in…" onBack={onBack} />
      </form>
    </FlowScreen>
  );
}

function RecoveryStep({
  req,
  onBack,
  onDone,
}: {
  req: SignInRequest;
  onBack: () => void;
  onDone: (signed: Awaited<ReturnType<typeof api.signIn>>) => void;
}) {
  const action = useAction(async (recoveryCode: string) => {
    onDone(await api.signIn({ ...req, recoveryCode }));
  });
  return (
    <FlowScreen
      icon={LifeBuoy}
      kicker="Recovery Kit"
      title="Use your recovery code"
      lede="Type the emergency Admin recovery code from your Recovery Kit. It works once: you get a new code to keep in its place, and you set up a Passkey or an authenticator app again."
    >
      <form
        className="flex flex-1 flex-col"
        onSubmit={(e) => {
          e.preventDefault();
          void action.run(String(new FormData(e.currentTarget).get("recoveryCode")).trim());
        }}
      >
        <div className="flex flex-col gap-3">
          <Label htmlFor="recoveryCode">Recovery code</Label>
          <Input
            id="recoveryCode"
            name="recoveryCode"
            autoComplete="off"
            autoCapitalize="characters"
            spellCheck={false}
            required
            autoFocus
            className="font-mono"
          />
        </div>
        <FormFooter error={action.error} pending={action.pending} label="Sign in" pendingLabel="Signing in…" onBack={onBack} />
      </form>
    </FlowScreen>
  );
}

/** NewCodeStep shows the recovery code that replaces the one just used, once. The used one works until this one is typed back. */
function NewCodeStep({ kit, kitToken, onDone }: { kit: NewRecoveryCode; kitToken: string; onDone: () => void }) {
  return (
    <FlowScreen
      icon={ShieldCheck}
      kicker="Keep this safe"
      title="Your new recovery code"
      lede="Replace the code in your Recovery Kit with this one, which is shown only now. Once you type it back, the one you used stops working."
    >
      <RecoveryKitSheet kit={kit} update />
      <ConfirmNewCode
        label="Continue"
        pendingLabel="Checking…"
        confirm={async (typed) => {
          try {
            await api.confirmRecoveryCode(kitToken, typed);
          } catch (err) {
            if (err instanceof ApiError && err.code === "recovery_kit_not_confirmed") throw new Error("That is not the new code.");
            throw err;
          }
          onDone();
        }}
      />
    </FlowScreen>
  );
}

/** safeNext is where to go after signing in: a path on this Hub, or home. */
function safeNext(next: string | null): string {
  return next && next.startsWith("/") && !next.startsWith("//") ? next : "/";
}

/** SignInPage is /sign-in. */
export function SignInPage() {
  const { session, signedIn } = useSession();
  const navigate = useNavigate();
  const [params] = useSearchParams();
  const next = safeNext(params.get("next"));
  if (session.state === "loading") return <Loading />;
  if (session.state === "signed-in") return <Navigate to={next} replace />;
  const restored = params.get("restored");
  // A sign-in link's token sits in the fragment, which never reaches a server log.
  const link = location.hash.slice(1) || undefined;
  return (
    <SignIn
      link={link}
      intro={
        link
          ? "This link stands in for your second step, once. Type your username and password, then set up a Passkey or an authenticator app."
          : restored === "partly"
          ? "Your Hub is back, but some Apps could not be restored: see Alerts once you are in."
          : restored
            ? "Your Hub is back. Sign in as before."
            : "Good to see you. Sign in to reach your Apps."
      }
      onDone={(user) => {
        signedIn(user);
        navigate(next, { replace: true });
      }}
    />
  );
}
