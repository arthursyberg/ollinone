import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";

/** NewPasswordFields asks for a new password twice; newPassword reads them. */
export function NewPasswordFields({ label = "Password", autoFocus = false, prefix = "" }: { label?: string; autoFocus?: boolean; prefix?: string }) {
  return (
    <>
      <Label htmlFor={prefix + "new-password"} className="mt-2">
        {label}
      </Label>
      <Input
        id={prefix + "new-password"}
        name={prefix + "newPassword"}
        type="password"
        autoComplete={prefix ? "section-personal new-password" : "new-password"}
        minLength={12}
        required
        autoFocus={autoFocus}
        aria-describedby={prefix + "new-password-hint"}
      />
      <p id={prefix + "new-password-hint"} className="text-sm text-muted-foreground">
        At least 12 characters.
      </p>
      <Label htmlFor={prefix + "new-password-again"}>{label} again</Label>
      <Input
        id={prefix + "new-password-again"}
        name={prefix + "newPasswordAgain"}
        type="password"
        autoComplete={prefix ? "section-personal new-password" : "new-password"}
        minLength={12}
        required
      />
    </>
  );
}

/** newPassword is the password typed into NewPasswordFields, if both match. */
export function newPassword(d: FormData, prefix = ""): string {
  const password = String(d.get(prefix + "newPassword"));
  if (password !== String(d.get(prefix + "newPasswordAgain"))) throw new Error("The two new passwords are not the same.");
  return password;
}
