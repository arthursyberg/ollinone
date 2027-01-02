import { useNavigate } from "react-router";

import { Passkeys } from "@/components/passkeys";
import { PageHeader } from "@/components/page-header";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Wordmark } from "@/components/wordmark";
import { useAction } from "@/lib/use-action";
import { SecondFactor } from "@/routes/security";
import { useSession, useUser } from "@/session";

/**
 * EnrollPage takes the place of every screen until the signed-in User has a
 * Passkey or an authenticator app: their password alone would not let them
 * back in.
 */
export function EnrollPage() {
  const { username } = useUser();
  const { signOut } = useSession();
  const navigate = useNavigate();
  const leave = useAction(async () => {
    await signOut();
    navigate("/sign-in", { replace: true });
  });
  return (
    <main className="mx-auto flex w-full max-w-2xl flex-col gap-8 px-5 pt-6 pb-10">
      <Wordmark />
      <PageHeader
        title="Protect your sign-in"
        lede={`Hello, ${username}. A password alone cannot sign you in. Set up a Passkey or an authenticator app to continue. Having both helps if you lose a device.`}
      />
      <Passkeys />
      <SecondFactor />
      {leave.error && <Alert variant="destructive">{leave.error}</Alert>}
      <Button variant="ghost" className="self-start" disabled={leave.pending} onClick={() => void leave.run()}>
        Sign out
      </Button>
    </main>
  );
}
