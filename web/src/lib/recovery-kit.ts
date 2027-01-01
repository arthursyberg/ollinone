import type { RecoveryKit } from "../api.ts";

/** The keys of a Recovery Kit, with what each is for. */
const keys = [
  {
    key: "recoveryCode",
    label: "Emergency Admin recovery code",
    use: "Resets the Admin's sign-in without their password or phone, and opens Tunnel Repair if the Tunnel breaks. Once used to sign in, the Hub shows a new one.",
  },
  {
    key: "backupKey",
    label: "Backup encryption key",
    use: "Opens your backups, and brings your Hub back on a new machine. Without it nobody can read them, not even you.",
  },
  {
    key: "diskRecoveryKey",
    label: "Disk recovery key",
    use: "Unlocks this machine's data disk if the machine cannot do it by itself.",
  },
] as const;

/** kitKeys is the keys kit holds, in the order its page lists them. */
export function kitKeys(kit: RecoveryKit) {
  return keys.flatMap((k) => {
    const value = kit[k.key];
    return value ? [{ ...k, value }] : [];
  });
}

/**
 * kitInstructions says how to use the keys kit holds, for someone who never
 * ran the Hub and has only the page. origin is the address to send them to
 * if the kit names none.
 */
export function kitInstructions(kit: RecoveryKit, origin: string): { title: string; steps: string[] }[] {
  const out: { title: string; steps: string[] }[] = [];
  if (kit.recoveryCode) {
    const urls = (kit.hubUrls?.length ? kit.hubUrls : [origin]).map((u) => `${u}/recover`);
    out.push({
      title: "If the Admin cannot sign in, or is not there",
      steps: [
        `On any phone or computer, open ${urls.join(" or, at home, ")}`,
        "Type the recovery code from this page and choose a new Admin password.",
        "Print or write down the new recovery code it shows: the one on this page then stops working.",
        `Turn on two-factor sign-in with an authenticator app on your phone.${kit.adminUsername ? ` From then on, sign in as ${kit.adminUsername}.` : ""}`,
      ],
    });
  }
  if (kit.backupKey)
    out.push({
      title: "If the machine is broken or gone",
      steps: ["Install OllinOne on a new machine and open its setup page.", "Choose to restore a backup, and type the backup encryption key."],
    });
  if (kit.diskRecoveryKey)
    out.push({
      title: "If the machine asks for a disk key when it starts",
      steps: ["Connect a screen and keyboard to it, and type the disk recovery key."],
    });
  return out;
}

/** recoveryKitText is the Recovery Kit as a text file to download. */
export function recoveryKitText(kit: RecoveryKit, origin: string, created: Date): string {
  const lines = ["OllinOne Recovery Kit", "", `Hub: ${kit.hubUrls?.length ? kit.hubUrls.join(", ") : origin}`];
  if (kit.adminUsername) lines.push(`Admin username: ${kit.adminUsername}`);
  lines.push(`Created: ${created.toISOString().slice(0, 10)}`);
  if (!kit.recoveryCode) lines.push("", "Emergency Admin recovery code: keep the one from your earlier Recovery Kit.");
  for (const k of kitKeys(kit)) lines.push("", `${k.label}:`, k.value, k.use);
  for (const part of kitInstructions(kit, origin)) lines.push("", part.title, ...part.steps.map((s, i) => `${i + 1}. ${s}`));
  lines.push("", "Keep this outside the Hub, somewhere safe. Anyone holding it can take over your Hub.");
  return lines.join("\n");
}

/** download saves text as a file named filename. */
export function download(filename: string, text: string) {
  const url = URL.createObjectURL(new Blob([text], { type: "text/plain" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  a.click();
  URL.revokeObjectURL(url);
}
