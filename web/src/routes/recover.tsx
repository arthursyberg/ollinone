import { LifeBuoy, ShieldCheck } from "lucide-react";
import * as React from "react";
import { useNavigate } from "react-router";

import { api, type RecoveryStarted } from "@/api";
import { ConfirmNewCode } from "@/components/confirm-new-code";
import { FlowScreen } from "@/components/flow-screen";
import { FormFooter } from "@/components/form-footer";
import { NewPasswordFields, newPassword } from "@/components/new-password";
import { RecoveryKitSheet } from "@/components/recovery-kit-sheet";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { useAction } from "@/lib/use-action";
import { useSession } from "@/session";

/**
 * RecoverPage is /recover, which the printed Recovery Kit names: whoever
 * holds it resets the Admin's sign-in with its recovery code alone. Nothing
 * changes until they type the new code back.
 */
export function RecoverPage() {
  const { signedIn } = useSession();
  const navigate = useNavigate();
  const [started, setStarted] = React.useState<RecoveryStarted | null>(null);
  const start = useAction(async (form: HTMLFormElement) => {
    const d = new FormData(form);
    setStarted(await api.startRecovery(String(d.get("recoveryCode")).trim(), newPassword(d)));
  });

  if (started)
    return (
      <FlowScreen
        icon={ShieldCheck}
        kicker="Keep this safe"
        title="Your new recovery code"
        lede={
          <>
            Nothing has changed yet. Print or write down this new code and keep it with your Recovery Kit. Once you type it back, the old one stops
            working and you are signed in as <strong className="text-foreground">{started.recoveryKit.adminUsername}</strong>, the Hub's Admin.
          </>
        }
      >
        <RecoveryKitSheet kit={started.recoveryKit} update />
        <ConfirmNewCode
          label="Reset the Admin's sign-in"
          pendingLabel="Resetting…"
          confirm={async (typed) => {
            const { user } = await api.completeRecovery(started.recoveryToken, typed);
            signedIn(user);
            // An Admin can do nothing before turning on a second factor.
            navigate("/security", { replace: true });
          }}
        />
      </FlowScreen>
    );
  return (
    <FlowScreen
      icon={LifeBuoy}
      kicker="Recovery Kit"
      title="Get back into your Hub"
      lede="With the printed Recovery Kit you can reset the Admin's sign-in, without their password or phone. Users keep theirs, and everything in the Apps stays as it is."
    >
      <form
        className="flex flex-1 flex-col"
        onSubmit={(e) => {
          e.preventDefault();
          void start.run(e.currentTarget);
        }}
      >
        <div className="flex flex-col gap-3">
          <Label htmlFor="recoveryCode">Emergency Admin recovery code</Label>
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
          <NewPasswordFields label="New Admin password" />
        </div>
        <FormFooter
          error={start.error}
          pending={start.pending}
          label="Continue"
          pendingLabel="Checking…"
          onBack={() => navigate("/sign-in")}
        />
      </form>
    </FlowScreen>
  );
}
