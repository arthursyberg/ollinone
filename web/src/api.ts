// Client for the Hub API (/api/v1). Every front-end action goes through it.

import type { Connection } from "./lib/connection";
import type { CreationJSON, RequestJSON } from "./lib/passkey";
import { retryTransient } from "./lib/retry";

export interface User {
  username: string;
  role: "admin" | "user";
  legacyAdmin?: boolean;
  /** Whether their authenticator app is set up. */
  secondFactor: boolean;
  /** Whether they have a Passkey that works at this address. */
  passkey: boolean;
  /** Either of the two. Until then the Hub only lets them set one up. */
  enrolled: boolean;
}

export interface UserInfo {
  username: string;
  role: "admin" | "user";
  secondFactor: boolean;
  passkey: boolean;
  createdAt: string;
  lastSignInAt: string | null;
}

export interface Link {
  id?: number;
  token: string;
  url: string;
  expiresAt: string;
}

export interface Invite {
  id: number;
  createdBy: string;
  createdAt: string;
  expiresAt: string;
}

// UserDeletion is a User Deletion: undoable until eraseAt, then sent to
// every App, each of which confirms it. username is null once erased.
export interface UserDeletion {
  id: string;
  username: string | null;
  deletedBy: string;
  deletedAt: string;
  eraseAt: string;
  erasedAt: string | null;
  canUndo: boolean;
  complete: boolean;
  apps: {
    id: string;
    name: string;
    installed: boolean;
    attempts: number;
    lastError?: string;
    nextAttemptAt?: string;
    confirmedAt: string | null;
  }[];
}

export interface SessionInfo {
  id: number;
  current: boolean;
  device: string;
  createdAt: string;
  lastSeenAt: string;
}

export interface SignInRequest {
  username: string;
  password: string;
  code?: string;
  /** The token of a sign-in link an Admin made. */
  link?: string;
  recoveryCode?: string;
}

export interface Passkey {
  id: number;
  name: string;
  domain: string;
  /** Whether it works at this address. */
  here: boolean;
  createdAt: string;
  lastUsedAt: string | null;
}

/** What finishing first-run setup hands out: links for each login's first sign-in elsewhere. */
export interface SetupDone {
  user: User;
  personalLink: Link;
  /** Present when the Hub is not served at the address setup ran at. */
  adminLink?: Link;
}

/** What a sign-in that an App started is for; see internal/api/app_sign_in.go. */
export interface AppSignInQuestion {
  configuration?: boolean;
  appId: string;
  appName: string;
}

export interface SignedIn {
  user: User;
  // Present when the Recovery Kit's emergency code was used: its
  // replacement, shown only once and in force once typed back.
  recoveryKit?: RecoveryKit & { recoveryCode: string };
  kitToken?: string;
}

/** A published application the tunnel needs in the Cloudflare dashboard. */
export interface TunnelRoute {
  hostname: string;
  service: string;
}

/** The steps of first-run setup, in order; see internal/api/tunnel.go. */
export type SetupStep = "tunnel" | "domain" | "verify" | "admin" | "done";

export interface SetupStatus {
  step: SetupStep;
  open: boolean;
  /** The door the page was reached by: the Core's own address, or the Tunnel. */
  door: "core" | "local" | "tunnel" | "";
  local?: boolean;
  localUrl?: string;
  appDomain?: string;
  homeNetwork: boolean;
  /** Whether this local HTTPS browser holds the setup claim. */
  claimed: boolean;
  /** Whether the tunnel is connected to Cloudflare now. */
  connected: boolean;
  domain?: string;
  hubUrl?: string;
  /** The routes to add in the Cloudflare dashboard, once the domain is typed. */
  routes?: TunnelRoute[];
  /** Whether the first Admin may still set or skip a Repair Key as setup's last step. */
  sshKeyStep?: boolean;
  // Present when first-run setup can restore a whole Hub from a backup.
  canRestore?: boolean;
  filesystems?: string[];
  // How the last whole-Hub restore went, if there was one.
  restore?: HubRestoreStatus;
}

export interface HubRestoreStatus {
  state: "restoring" | "restored" | "failed";
  backupTakenAt: string;
  error?: string;
  problems?: string[];
  updatedAt: string;
}

/** The keys of a Recovery Kit, and what its page says about using them. */
export interface RecoveryKit {
  adminUsername?: string;
  /** The Hub's addresses, the one that works away from home first. */
  hubUrls?: string[];
  recoveryCode?: string;
  diskRecoveryKey?: string;
  backupKey?: string;
}

export interface SetupStarted {
  setupToken: string;
  recoveryKit: RecoveryKit & { recoveryCode: string };
}

/** A recovery begun with the Recovery Kit: its new code, in force once typed back. */
export interface RecoveryStarted {
  recoveryToken: string;
  recoveryKit: RecoveryKit & { recoveryCode: string };
}

/** A whole new Recovery Kit, in force once its code is typed back. */
export interface NewKit {
  kitToken: string;
  recoveryKit: RecoveryKit & { recoveryCode: string };
}

export interface RecoveryKitStatus {
  backupKeySaved: boolean;
  // Present until an Admin confirms saving the backup key.
  backupKey?: string;
}

export interface Backup {
  id: string;
  takenAt: string;
  kind: "nightly" | "on-demand" | "pre-update";
  apps: string[];
}

export interface Backups {
  backups: Backup[];
  lastSuccessAt: string | null;
  lastFailureAt: string | null;
  lastError: string;
}

/** How long backups are kept: critical goes back 12 months, standard 4 weeks; exclude leaves files out. */
export type RetentionLevel = "critical" | "standard" | "exclude";

/** One database or storage area of an App, and how long a destination keeps its backups. */
export interface RetainedItem {
  name: string;
  class: string;
  recommended: RetentionLevel;
  level: RetentionLevel;
}

/**
 * How long one destination keeps one App's backups. data and media are what
 * the Admin chose, or empty to follow the App Package: data for databases,
 * configuration and data, which cannot be left out, and media for media and
 * caches.
 */
export interface AppRetention {
  app: string;
  destination: Destination["name"];
  data: RetentionLevel | "";
  media: RetentionLevel | "";
  items: RetainedItem[];
}

/** What a backup does not hold of an App: one storage area, or all of its data when it has no name. */
export interface Omission {
  app: string;
  name?: string;
  class?: string;
  reason: "excluded" | "expired";
}

/** omittedBy returns what a backup leaves out, when a restore was refused until the Admin has seen it. */
export function omittedBy(err: unknown): Omission[] | null {
  return err instanceof ApiError && err.code === "backup_omits" ? (err.data.omitted as Omission[]) : null;
}

export type DestinationKind = "hub-disk" | "folder" | "drive" | "nfs" | "smb" | "s3";

// A place backups go: the Hub's disk, an external drive or share
// ("external") or an S3-compatible bucket ("bucket"). Secrets are never
// sent back; hasSecret says one is kept.
export interface Destination {
  name: "hub-disk" | "external" | "bucket";
  kind: DestinationKind;
  description: string;
  path?: string;
  label?: string;
  filesystem?: string;
  server?: string;
  share?: string;
  username?: string;
  endpoint?: string;
  bucket?: string;
  prefix?: string;
  region?: string;
  accessKeyId?: string;
  hasSecret: boolean;
  addedAt: string | null;
  lastSuccessAt: string | null;
  lastFailureAt: string | null;
  lastError: string;
  lastTestAt: string | null;
  lastTestApp: string;
  lastTestError: string;
  /** When a Test Restore was put off for want of space, if none has run since, and why. */
  lastTestSkippedAt: string | null;
  lastTestSkipped: string;
  /** When the next backup there began to wait for the internet. */
  pausedSince: string | null;
  /** The Recovery Kits one of which still opens it, until it is synchronized with the newest. */
  olderKits?: OlderKit[];
}

/** A replaced Recovery Kit: how its backup key starts, and when it was saved. */
export interface OlderKit {
  keyStart: string;
  savedAt: string | null;
}

export interface TestRestoreResult {
  destination: string;
  app: string;
  ok: boolean;
  error?: string;
  /** Not tested, because the Hub has no internet. */
  paused?: boolean;
  /** Why it was not tested, when there was no backup or too little space. Never with ok. */
  skipped?: string;
}

export interface Update {
  from: string;
  to: string;
  notes?: string;
  startedAt: string;
  finishedAt: string;
  outcome: "updated" | "rolled-back" | "rollback-failed";
  reason?: string;
}

export interface Updates {
  // null until the Core first updates: it runs what it was installed with.
  release: string | null;
  checkedAt: string | null;
  checkError?: string;
  history: Update[];
  /** Whether the Core can be asked to check now; if not, it still does every night. */
  canCheckNow: boolean;
  /** The check or update under way, asked for or nightly. */
  run: UpdateRun | null;
  /** When the last check, and any update after it, ended. */
  finishedAt: string | null;
}

export interface UpdateRun {
  startedAt: string;
  step: "checking" | "downloading" | "installing" | "rolling-back";
  /** The Release being installed or given up; missing while checking. */
  release?: string;
}

export interface ShopApp {
  release: string;
  id: string;
  name: string;
  version: string;
  description: string;
  category: string;
  license: string;
  author: string;
  source: "official" | "community";
  // unreviewed marks an App from the Community Source, which the OllinOne
  // team has not reviewed.
  unreviewed: boolean;
  // icon and screenshots are Hub addresses of the package's images.
  icon: string;
  screenshots: string[];
  needs: AppNeeds;
  installed: boolean;
  // keptData: installing it picks up the App Data it kept when it was
  // Uninstalled.
  keptData: boolean;
  settings: AppSetting[];
}

// AppNeeds is the App Data an App needs from the Hub.
export interface AppNeeds {
  databases: { name: string; engine: string; version?: string; isolated?: boolean; extensions?: string[] }[];
  storage: string[];
  secrets: string[];
}

// ShopQuery narrows the Shop; empty fields match everything.
export interface ShopQuery {
  q?: string;
  category?: string;
  source?: "" | "official" | "community";
}

// AppSetting is a setting the App Package asks the Admin to fill in.
export interface AppSetting {
  key: string;
  label: string;
  type: "string" | "number" | "boolean" | "secret";
  default?: string | number | boolean;
  required: boolean;
}

export type SettingValues = Record<string, string | number | boolean>;

export interface InstalledApp {
  id: string;
  name: string;
  version: string;
  source: string;
  url: string;
  // The Hub's address for the App's icon; it answers 404 when there is none.
  icon: string;
}

export interface Tunnel {
  local?: boolean;
  domain?: string;
  tunnelId?: string;
  connected: boolean;
  hubUrl?: string;
  /** The service the tunnel's published applications point at. */
  origin: string;
}

/**
 * A change of the Tunnel's token or domain, from settings or Tunnel Repair;
 * see internal/api/tunnel_change.go. It ends as done, failed, expired or
 * cancelled, and only done saves it.
 */
export interface TunnelChange {
  state: "connecting" | "verifying" | "moving" | "undoing" | "done" | "failed" | "expired" | "cancelled";
  domain: string;
  tunnelId: string;
  hubUrl: string;
  /** The routes to add in the Cloudflare dashboard for the new tunnel. */
  routes: TunnelRoute[];
  /** When a verifying change is given up. */
  expiresAt?: string;
  /** The one-time link that proves the routes work; shown only when made. */
  url?: string;
  /** cloudflared's last lines, when the new token did not connect. */
  logs?: string[];
  /** Why it failed, or what is left undone. */
  error?: string;
}

/** Tunnel Repair, at local HTTPS; see internal/api/tunnel_repair.go. */
export interface TunnelRepairStatus {
  open: boolean;
  /** Whether Local access is on. */
  local?: boolean;
  /** Where this was asked: at the Core's own address there is only the way to localUrl. */
  door?: "core" | "local";
  localUrl?: string;
  domain?: string;
  hubUrl?: string;
  change?: TunnelChange;
}

/** Local access once a repair turned it on; see internal/api/ingress_repair.go. */
export interface LocalRepaired {
  hubUrl: string;
  /** The names to point at the Core at home. */
  hostnames: string[];
}

/** The Repair Key: the one SSH key that may log in to the Core; see internal/api/ssh_key.go. */
export interface RepairKey {
  type: string;
  fingerprint: string;
  comment: string;
}

// AppRestriction is who may open an App: everyone, or only the Users
// named.
export interface AppRestriction {
  restricted: boolean;
  users: string[];
}

export interface AppStatus extends InstalledApp {
  state: "running" | "stopped" | "restarting" | "down" | "updating";
  health: "healthy" | "unhealthy" | "unknown";
  healthDetail?: string;
  restarts: number;
  dataBytes: number;
  update: AppUpdate | null;
  rollback: AppRollback | null;
}

// AppUpdate is a newer version of an installed App. The Hub installs it at
// night, unless that is turned off or it waits for an Admin.
export interface AppUpdate {
  appId: string;
  name: string;
  from: string;
  version: string;
  changes: string;
  source: string;
  /** What to expect when backing the App up keeps it shut for long. */
  warning?: string;
  /** Why the Hub does not install it by itself, if so. */
  waits?: string;
}

// AppRollback is what rolling an App's last update back returns it to.
export interface AppRollback {
  version: string;
  backup: string;
  updatedAt: string;
}

export interface LogLine {
  container: string;
  stream: "stdout" | "stderr";
  time: string;
  text: string;
}

// KeptData is the App Data an Uninstalled App kept, until it is installed
// again or Purged.
export interface KeptData {
  appId: string;
  name: string;
  uninstalledAt: string | null;
  // bytes is null when its size could not be measured.
  bytes: number | null;
  // unsafe: a change to it did not finish, so installing the App again
  // brings it back first.
  unsafe?: boolean;
}

export interface Alert {
  id: number;
  severity: "info" | "warning" | "critical";
  acknowledged: boolean;
  snoozedUntil?: string;
  kind: string;
  subject: string;
  message: string;
  raisedAt: string;
  updatedAt: string;
}

export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    /** The whole error body, for errors that carry more (such as logs). */
    readonly data: Record<string, unknown> = {},
  ) {
    super(message);
  }

  /** Whether the Hub itself said so, not Cloudflare or a server in between. */
  get fromHub(): boolean {
    return this.code !== "unknown";
  }
}

async function callOnce<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(`/api/v1${path}`, {
    method,
    credentials: "same-origin",
    headers: body === undefined ? {} : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (res.status === 204) return undefined as T;
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    const err = data?.error ?? {};
    throw new ApiError(res.status, err.code ?? "unknown", err.message || `The Hub did not answer (error ${res.status}).`, data);
  }
  return data as T;
}

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  if (method === "GET") return retryTransient(() => callOnce<T>(method, path, body));
  return callOnce<T>(method, path, body);
}

export const api = {
  setupStatus: () => call<SetupStatus>("GET", location.pathname === "/trust" ? "/setup?trust" : "/setup"),
  startSetup: (username: string, password: string, personalUsername: string, personalPassword: string) =>
    call<SetupStarted>("POST", "/setup", { username, password, personalUsername, personalPassword }),
  completeSetup: (setupToken: string, recoveryCode: string) =>
    call<SetupDone>("POST", "/setup/complete", { setupToken, recoveryCode }),
  setupLocal: () => call<SetupStatus>("POST", "/setup/local"),
  setupTunnel: (token: string, local: boolean) => call<SetupStatus>("POST", "/setup/tunnel", { token, local }),
  setupDomain: (domain: string) => call<SetupStatus>("POST", "/setup/domain", { domain }),
  setupLink: () => call<{ url: string }>("POST", "/setup/verify"),
  claimSetup: (token: string) => call<SetupStatus>("POST", "/setup/claim", { token }),
  setupRepairKey: (key: string) => call<{ key: RepairKey }>("POST", "/setup/ssh-key", { key }),
  skipRepairKey: () => call<void>("POST", "/setup/ssh-key/skip"),
  restoreHub: (body: Record<string, string | boolean>, review?: Record<string, string>) => call<{ backup: { id: string; takenAt: string } }>("POST", "/setup/restore", { ...body, review }),
  session: () => call<{ user: User }>("GET", "/session"),
  migrateAdmin: (req: { operator: string; username: string; password: string; recoveryCode: string }) =>
    call<SignedIn>("POST", "/admin-migration", req),
  signIn: (req: SignInRequest) => call<SignedIn>("POST", "/session", req),
  confirmRecoveryCode: (kitToken: string, recoveryCode: string) =>
    call<void>("POST", "/session/recovery-code", { kitToken, recoveryCode }),
  startPasskeySignIn: () => call<{ challenge: string; options: RequestJSON }>("POST", "/session/passkey/options"),
  passkeySignIn: (answer: { challenge: string; credential: unknown }) =>
    call<{ user: User }>("POST", "/session/passkey", answer),
  signOut: () => call<void>("DELETE", "/session"),

  join: (token: string, username: string, password: string) =>
    call<{ user: User }>("POST", "/join", { token, username, password }),
  completePasswordReset: (token: string, password: string) =>
    call<void>("POST", "/password-reset", { token, password }),

  changePassword: (currentPassword: string, newPassword: string) =>
    call<void>("PUT", "/me/password", { currentPassword, newPassword }),
  startSecondFactor: () => call<{ secret: string; uri: string }>("POST", "/me/second-factor"),
  confirmSecondFactor: (code: string) => call<void>("POST", "/me/second-factor/confirm", { code }),
  turnOffSecondFactor: (code: string) => call<void>("DELETE", "/me/second-factor", { code }),
  passkeys: () =>
    call<{ passkeys: Passkey[]; domain: string; temporaryDomain: boolean }>("GET", "/me/passkeys"),
  startPasskey: (acceptTemporaryDomain: boolean) =>
    call<{ challenge: string; options: CreationJSON }>("POST", "/me/passkeys/options", { acceptTemporaryDomain }),
  finishPasskey: (answer: { challenge: string; credential: unknown; name: string }) =>
    call<Passkey>("POST", "/me/passkeys", answer),
  removePasskey: (id: number) => call<void>("DELETE", `/me/passkeys/${id}`),
  sessions: () => call<{ sessions: SessionInfo[] }>("GET", "/me/sessions"),
  revokeSession: (id: number) => call<void>("DELETE", `/me/sessions/${id}`),

  users: () => call<{ users: UserInfo[] }>("GET", "/users"),
  createPasswordReset: (username: string) =>
    call<Link>("POST", `/users/${encodeURIComponent(username)}/password-reset`),
  createSignInLink: (username: string) =>
    call<Link>("POST", `/users/${encodeURIComponent(username)}/sign-in-link`),
  resetSecondFactor: (username: string) => call<void>("DELETE", `/users/${encodeURIComponent(username)}/second-factor`),
  deleteUser: (username: string) => call<UserDeletion>("DELETE", `/users/${encodeURIComponent(username)}`),
  userDeletions: () => call<{ deletions: UserDeletion[] }>("GET", "/user-deletions"),
  undoUserDeletion: (id: string) => call<UserInfo>("POST", `/user-deletions/${encodeURIComponent(id)}/undo`),
  invites: () => call<{ invites: Invite[] }>("GET", "/invites"),
  createInvite: () => call<Link>("POST", "/invites"),
  revokeInvite: (id: number) => call<void>("DELETE", `/invites/${id}`),

  updates: () => call<Updates>("GET", "/updates"),
  /** Asks the Core to check now, and to install a newer Release if there is one. */
  checkForUpdates: () => call<{ requestedAt: string }>("POST", "/updates/check"),
  alerts: () => call<{ alerts: Alert[]; history: Alert[] }>("GET", "/alerts"),
  respondAlert: (id: number, action: "acknowledge" | "snooze") =>
    call<void>("POST", `/alerts/${action}`, { id }),
  /** The key to subscribe this browser with, and whether Critical Alerts are pushed to it. */
  push: () => call<{ publicKey: string; registered: boolean }>("GET", "/push"),
  registerPush: (subscription: PushSubscriptionJSON) => call<void>("PUT", "/push", subscription),
  unregisterPush: () => call<void>("DELETE", "/push"),
  internet: () => call<Connection>("GET", "/internet"),
  tunnel: () => call<Tunnel>("GET", "/tunnel"),
  setLocalAccess: (local: boolean) => call<Tunnel>("PUT", "/tunnel/local", { local }),
  localRecords: (domain: string, address: string) => call<{ records: string }>("GET", `/canonical-domain?${new URLSearchParams({ domain, address })}`),
  canonicalDomain: (domain: string, subdomain: string, username: string, password: string) => call<Tunnel>("POST", "/canonical-domain", { domain, subdomain, username, password }),
  startTunnelChange: (token: string, domain: string) => call<TunnelChange>("POST", "/tunnel/change", { token, domain }),
  tunnelChange: () => call<TunnelChange>("GET", "/tunnel/change"),
  cancelTunnelChange: () => call<TunnelChange>("DELETE", "/tunnel/change"),
  /** Finishes a change, from settings or Tunnel Repair, whose link was followed. */
  verifyTunnelChange: (token: string) => call<Tunnel & { warning?: string }>("POST", "/tunnel/change/verify", { token }),
  tunnelRepair: () => call<TunnelRepairStatus>("GET", "/tunnel-repair"),
  repairTunnel: (recoveryCode: string, token: string, domain: string) =>
    call<{ change: TunnelChange }>("POST", "/tunnel-repair", { recoveryCode, token, domain }),
  repairLocal: (recoveryCode: string) => call<LocalRepaired>("POST", "/ingress-repair/local", { recoveryCode }),

  /** hostManaged: OllinOne shares this machine, and takes no Repair Key. */
  repairKey: () => call<{ key: RepairKey | null; hostManaged?: boolean }>("GET", "/ssh-key"),
  setRepairKey: (key: string) => call<{ key: RepairKey }>("PUT", "/ssh-key", { key }),
  removeRepairKey: () => call<void>("DELETE", "/ssh-key"),

  shop: (query: ShopQuery = {}) => {
    const params = new URLSearchParams();
    for (const [k, v] of Object.entries(query)) if (v) params.set(k, v);
    const qs = params.toString();
    return call<{ apps: ShopApp[]; categories: string[] }>("GET", "/shop" + (qs ? "?" + qs : ""));
  },
  shopApp: (id: string) => call<{ app: ShopApp }>("GET", `/shop/${encodeURIComponent(id)}`),
  refreshShop: () => call<{ apps: ShopApp[]; categories: string[] }>("POST", "/shop/refresh"),
  // apps are the Apps the signed-in User may open; allApps every installed
  // App, for Admins.
  apps: () => call<{ apps: InstalledApp[] }>("GET", "/apps"),
  allApps: () => call<{ apps: InstalledApp[] }>("GET", "/apps?all=true"),
  appRestriction: (id: string) => call<AppRestriction>("GET", `/apps/${encodeURIComponent(id)}/restriction`),
  setAppRestriction: (id: string, r: AppRestriction) =>
    call<AppRestriction>("PUT", `/apps/${encodeURIComponent(id)}/restriction`, r),
  appSignInQuestion: (request: string) => call<AppSignInQuestion>("GET", `/app-sign-in/${encodeURIComponent(request)}`),
  approveAppSignIn: (request: string) => call<{ redirect: string }>("POST", "/app-sign-in", { request }),
  install: (appId: string, release: string, settings: SettingValues = {}) =>
    call<{ app: InstalledApp }>("POST", "/apps", { appId, release, settings }),
  appUpdates: () => call<{ updates: AppUpdate[]; automatic: boolean }>("GET", "/apps/updates"),
  setAutomaticAppUpdates: (automatic: boolean) =>
    call<{ automatic: boolean }>("PUT", "/apps/updates/automatic", { automatic }),
  updateApp: (id: string, version: string) =>
    call<{ app: InstalledApp; backup: string }>("POST", `/apps/${encodeURIComponent(id)}/update`, { version }),
  rollBackApp: (id: string) => call<{ app: InstalledApp }>("POST", `/apps/${encodeURIComponent(id)}/rollback`),
  appStatus: (id: string) => call<{ app: AppStatus }>("GET", `/apps/${encodeURIComponent(id)}`),
  appAction: (id: string, action: "stop" | "start" | "restart") =>
    call<{ app: AppStatus }>("POST", `/apps/${encodeURIComponent(id)}/${action}`),
  rotateCredentials: (id: string) =>
    call<{ app: AppStatus }>("POST", `/apps/${encodeURIComponent(id)}/rotate-credentials`),
  appLogs: (id: string, tail = 200) =>
    call<{ lines: LogLine[] }>("GET", `/apps/${encodeURIComponent(id)}/logs?tail=${tail}`),
  uninstall: (id: string) => call<void>("DELETE", `/apps/${encodeURIComponent(id)}`),
  backups: () => call<Backups>("GET", "/backups"),
  takeBackup: () => call<{ backup: Backup }>("POST", "/backups"),
  restoreApp: (backupId: string, appId: string, withoutOmitted: boolean) =>
    call<void>("POST", `/backups/${encodeURIComponent(backupId)}/restore`, { app: appId, withoutOmitted }),
  retention: () => call<{ retention: AppRetention[] }>("GET", "/backups/retention"),
  setRetention: (app: string, destination: string, choice: Pick<AppRetention, "data" | "media">) =>
    call<void>("PUT", `/backups/retention/${encodeURIComponent(app)}/${destination}`, choice),
  destinations: () => call<{ destinations: Destination[]; filesystems: string[] }>("GET", "/backups/destinations"),
  setDestination: (name: "external" | "bucket", settings: Record<string, string>) =>
    call<void>("PUT", `/backups/destinations/${name}`, settings),
  removeDestination: (name: string) => call<void>("DELETE", `/backups/destinations/${encodeURIComponent(name)}`),
  testRestore: () => call<{ results: TestRestoreResult[] }>("POST", "/backups/test-restore"),
  recoveryKit: () => call<RecoveryKitStatus>("GET", "/recovery-kit"),
  recoveryKitSaved: (backupKey: string) => call<{ backupKeySaved: boolean }>("POST", "/recovery-kit/saved", { backupKey }),
  startRecovery: (recoveryCode: string, password: string) =>
    call<RecoveryStarted>("POST", "/recovery", { recoveryCode, password }),
  completeRecovery: (recoveryToken: string, recoveryCode: string) =>
    call<{ user: User }>("POST", "/recovery/complete", { recoveryToken, recoveryCode }),
  newRecoveryKit: (password: string) => call<NewKit>("POST", "/recovery-kit/new", { password }),
  newRecoveryKitSaved: (kitToken: string, recoveryCode: string) =>
    call<void>("POST", "/recovery-kit/new/complete", { kitToken, recoveryCode }),
  keptData: () => call<{ keptData: KeptData[] }>("GET", "/kept-data"),
  purge: (id: string, confirm: string) =>
    call<void>("POST", `/kept-data/${encodeURIComponent(id)}/purge`, { confirm }),
};
