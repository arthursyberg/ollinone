import { ShieldCheck } from "lucide-react";
import { useNavigate } from "react-router";

import { api } from "@/api";
import { FlowScreen } from "@/components/flow-screen";
import { FormFooter } from "@/components/form-footer";
import { NewPasswordFields, newPassword } from "@/components/new-password";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { useAction } from "@/lib/use-action";
import { useSession, useUser } from "@/session";

export function AdminMigration() {
  const { username: operator } = useUser();
  const { signedIn, signOut } = useSession();
  const navigate = useNavigate();
  const action = useAction(async (data: FormData) => {
    const { user } = await api.migrateAdmin({
      operator,
      username: String(data.get("username")),
      password: newPassword(data),
      recoveryCode: String(data.get("recoveryCode")),
    });
    signedIn(user);
    navigate("/security", { replace: true });
  });
  const switchOperator = useAction(async () => {
    await signOut();
    navigate("/sign-in", { replace: true });
  });
  return (
    <FlowScreen
      icon={ShieldCheck}
      kicker="Hub upgrade"
      title="Choose one operator"
      lede="The operator will use a separate Admin login for settings. Everyone keeps their personal login, files and sharing. Former Admins and all Apps will need to sign in again."
    >
      <p className="mb-5 break-words">
        Signed in as <strong>{operator}</strong>. If you’ll manage this Hub, choose a new username and a different
        password. Verify your Recovery Kit, then set up two-factor sign-in.
      </p>
      <form
        className="flex flex-1 flex-col gap-3"
        onSubmit={(e) => {
          e.preventDefault();
          void action.run(new FormData(e.currentTarget));
        }}
      >
        <Label htmlFor="username">Admin username</Label>
        <Input id="username" name="username" autoComplete="username" autoCapitalize="none" required />
        <NewPasswordFields label="Admin password" />
        <Label htmlFor="recoveryCode">Recovery code</Label>
        <Input id="recoveryCode" name="recoveryCode" type="password" autoComplete="off" required />
        <FormFooter
          error={action.error || switchOperator.error}
          pending={action.pending || switchOperator.pending}
          label={`Choose ${operator} as operator`}
          pendingLabel="Updating sign-in…"
        >
          <Button type="button" variant="ghost" size="lg" disabled={action.pending || switchOperator.pending}
            onClick={() => void switchOperator.run()}>
            Sign in as another former Admin
          </Button>
        </FormFooter>
      </form>
    </FlowScreen>
  );
}
