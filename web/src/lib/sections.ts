import { Archive, Bell, Globe, House, KeyRound, LayoutGrid, LockKeyhole, type LucideIcon, RefreshCw, ServerCog, Store, Users } from "lucide-react";

/** Area is one of the Hub's four places, as the main navigation shows them. */
export type Area = "home" | "shop" | "people" | "system";

export const areas: { area: Area; to: string; label: string; icon: LucideIcon }[] = [
  { area: "home", to: "/", label: "Home", icon: House },
  { area: "shop", to: "/settings/shop", label: "Shop", icon: Store },
  { area: "people", to: "/settings/users", label: "People", icon: Users },
  { area: "system", to: "/settings", label: "System", icon: ServerCog },
];

/** Section is one Admin screen, in the area it belongs to. */
export interface Section {
  area: Area;
  to: string;
  label: string;
  detail: string;
  /** words also find it in the palette. */
  words?: string;
  icon: LucideIcon;
}

export const sections: Section[] = [
  { area: "shop", to: "/settings/shop", label: "Shop", detail: "Find and install Apps", words: "install add", icon: Store },
  { area: "people", to: "/settings/users", label: "Users", detail: "Invite, promote and delete Users", words: "people invite", icon: Users },
  { area: "people", to: "/settings/restrictions", label: "Restrictions", detail: "Who may open each App", words: "access permission", icon: LockKeyhole },
  { area: "system", to: "/settings", label: "Overview", detail: "How the whole Hub is doing", words: "system settings status", icon: ServerCog },
  { area: "system", to: "/settings/apps", label: "Apps", detail: "Running Apps, updates and logs", words: "uninstall purge", icon: LayoutGrid },
  { area: "system", to: "/settings/backups", label: "Backups", detail: "Where backups go, and restoring", words: "restore drive bucket", icon: Archive },
  { area: "system", to: "/settings/updates", label: "Updates", detail: "The Release this Hub runs, and App updates", words: "version release", icon: RefreshCw },
  { area: "system", to: "/settings/alerts", label: "Alerts", detail: "What needs you", words: "problems", icon: Bell },
  { area: "system", to: "/settings/tunnel", label: "Tunnel", detail: "How the Hub is reached", words: "domain cloudflare address", icon: Globe },
  { area: "system", to: "/settings/ssh", label: "SSH", detail: "The key that may log in for repairs", words: "repair key", icon: KeyRound },
];

/** areaOf is the area a page address is in, or null for one in none, such as the account's. */
export function areaOf(pathname: string): Area | null {
  if (pathname === "/") return "home";
  if (!/^\/settings(\/|$)/.test(pathname)) return null;
  const in_ = (to: string) => pathname === to || pathname.startsWith(`${to}/`);
  return sections.find((s) => s.to !== "/settings" && in_(s.to))?.area ?? "system";
}
