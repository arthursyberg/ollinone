import { ShieldCheck } from "lucide-react";
import * as React from "react";
import { Link, Navigate, useNavigate } from "react-router";

import { api, type NewKit } from "@/api";
import { ConfirmNewCode } from "@/components/confirm-new-code";
import { FlowScreen, Loading } from "@/components/flow-screen";
import { FormFooter } from "@/components/form-footer";
import { RecoveryKitSheet } from "@/components/recovery-kit-sheet";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { useAction } from "@/lib/use-action";
import { useLoad } from "@/lib/use-load";
import { useUser } from "@/session";

/**
 * RecoveryKitPage is /recovery-kit: it asks an Admin to add the backup key
 * to their Recovery Kit, which a Hub set up before backups existed did not
 * include, and to type it back once saved. With nothing to add, it offers
 * a whole new Kit for one that was lost or seen.
 */
export function RecoveryKitPage() {
  const user = useUser();
  if (user.role !== "admin" || !user.secondFactor) return <Navigate to="/" replace />;
  return <RecoveryKitPrompt />;
}

function RecoveryKitPrompt() {
  const navigate = useNavigate();
  const [kit] = useLoad(() => api.recoveryKit());
  const action = useAction(async (typed: string) => {
    await api.recoveryKitSaved(typed);
    navigate("/", { replace: true });
  });

  if (kit.state === "loading") return <Loading />;
  if (kit.state === "failed")
    return (
      <FlowScreen icon={ShieldCheck} title="Your Recovery Kit">
        <Alert variant="destructive">{kit.message}</Alert>
        <BackHome />
      </FlowScreen>
    );
  const backupKey = kit.data.backupKey;
  if (kit.data.backupKeySaved || !backupKey)
    return (
      <UpToDate />
    );

  return (
    <FlowScreen
      icon={ShieldCheck}
      kicker="Keep this safe"
      title="Update your Recovery Kit"
      lede="Your Hub backs everything up every night, encrypted with the key below. Without it, nobody can open the backups, not even you, if this machine dies. Add it to your Recovery Kit and keep it outside the Hub."
    >
      <RecoveryKitSheet kit={{ backupKey }} update />
      <form
        className="mt-6 flex flex-1 flex-col print:hidden"
        onSubmit={(e) => {
          e.preventDefault();
          void action.run(String(new FormData(e.currentTarget).get("backupKey")));
        }}
      >
        <div className="flex flex-col gap-3">
          <Label htmlFor="backupKey">Type the backup encryption key back to confirm you saved it</Label>
          <Input id="backupKey" name="backupKey" autoComplete="off" spellCheck={false} required className="font-mono" />
        </div>
        <div className="mt-auto flex flex-col gap-2 pt-6">
          {action.error && <Alert variant="destructive">{action.error}</Alert>}
          <Button type="submit" size="lg" disabled={action.pending} className="w-full">
            {action.pending ? "Checking…" : "I saved it"}
          </Button>
          <Button asChild variant="ghost" size="lg" className="w-full">
            <Link to="/">Later</Link>
          </Button>
        </div>
      </form>
    </FlowScreen>
  );
}

/** UpToDate offers a whole new Kit, which takes the Admin's password. */
function UpToDate() {
  const [step, setStep] = React.useState<"start" | "password" | "done" | NewKit>("start");
  const make = useAction(async (password: string) => setStep(await api.newRecoveryKit(password)));
  if (step === "done")
    return (
      <FlowScreen
        icon={ShieldCheck}
        kicker="All set"
        title="Your new Recovery Kit is in force"
        lede="The recovery code on the old page no longer works. Destroy that page: its other keys still do."
      >
        <BackHome />
      </FlowScreen>
    );
  if (step === "start")
    return (
      <FlowScreen icon={ShieldCheck} title="Your Recovery Kit is up to date" lede="It holds everything needed to restore your backups.">
        <div className="mt-auto flex flex-col gap-2">
          <Button asChild size="lg" className="w-full">
            <Link to="/">Go home</Link>
          </Button>
          <Button type="button" variant="ghost" size="lg" className="w-full" onClick={() => setStep("password")}>
            Lost it? Make a new one
          </Button>
        </div>
      </FlowScreen>
    );
  if (step === "password")
    return (
      <FlowScreen
        icon={ShieldCheck}
        kicker="Recovery Kit"
        title="Make a new Recovery Kit"
        lede="You get a whole new page with a new recovery code. Your backup encryption key stays the same. The page you have keeps working until you confirm the new one."
      >
        <form
          className="flex flex-1 flex-col"
          onSubmit={(e) => {
            e.preventDefault();
            void make.run(String(new FormData(e.currentTarget).get("password")));
          }}
        >
          <div className="flex flex-col gap-3">
            <Label htmlFor="password">Your Admin password</Label>
            <Input id="password" name="password" type="password" autoComplete="current-password" required autoFocus />
          </div>
          <FormFooter error={make.error} pending={make.pending} label="Continue" pendingLabel="Checking…" onBack={() => setStep("start")} />
        </form>
      </FlowScreen>
    );
  return (
    <FlowScreen
      icon={ShieldCheck}
      kicker="Keep this safe"
      title="Your new Recovery Kit"
      lede="Print this page and keep it outside the Hub: the recovery code is shown only now."
    >
      <RecoveryKitSheet kit={step.recoveryKit} />
      <ConfirmNewCode
        label="I saved it"
        pendingLabel="Checking…"
        confirm={async (typed) => {
          await api.newRecoveryKitSaved(step.kitToken, typed);
          setStep("done");
        }}
      />
    </FlowScreen>
  );
}

function BackHome() {
  return (
    <Button asChild size="lg" className="mt-auto w-full">
      <Link to="/">Go home</Link>
    </Button>
  );
}
