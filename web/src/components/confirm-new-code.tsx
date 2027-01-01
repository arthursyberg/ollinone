import { FormFooter } from "@/components/form-footer";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { useAction } from "@/lib/use-action";

/** ConfirmNewCode asks for a new recovery code to be typed back; confirm gets what was typed, and throws to refuse it. */
export function ConfirmNewCode({ label, pendingLabel, confirm }: { label: string; pendingLabel: string; confirm: (typed: string) => Promise<void> }) {
  const action = useAction(confirm);
  return (
    <form
      className="mt-6 flex flex-1 flex-col print:hidden"
      onSubmit={(e) => {
        e.preventDefault();
        void action.run(String(new FormData(e.currentTarget).get("confirm")));
      }}
    >
      <div className="flex flex-col gap-3">
        <Label htmlFor="confirm">Type the new code to confirm you saved it</Label>
        <Input
          id="confirm"
          name="confirm"
          autoComplete="off"
          autoCapitalize="characters"
          spellCheck={false}
          required
          className="font-mono"
        />
      </div>
      <FormFooter error={action.error} pending={action.pending} label={label} pendingLabel={pendingLabel} />
    </form>
  );
}
