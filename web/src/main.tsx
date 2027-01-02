import "./index.css";

import * as React from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter, Navigate, Route, Routes, useLocation } from "react-router";

import { AppShell } from "@/components/app-shell";
import { Loading } from "@/components/flow-screen";
import { lazyScreen } from "@/lib/lazy-screen";
import { AppSignInPage } from "@/routes/app-sign-in";
import { NotFound, SignedIn } from "@/routes/gates";
import { Launcher } from "@/routes/launcher";
import { SettingsLayout, SettingsOverview } from "@/routes/settings";
import { SetupPage } from "@/routes/setup";
import { SignInPage } from "@/routes/sign-in";
import { SessionProvider, useSession } from "@/session";

// What everyone opens comes with the page; each other screen is fetched
// when it first opens.
const AdminMigration = lazyScreen(() => import("@/routes/admin-migration"), "AdminMigration");
const AlertsPage = lazyScreen(() => import("@/routes/alerts-page"), "AlertsPage");
const AppPage = lazyScreen(() => import("@/routes/apps"), "AppPage");
const AppsPage = lazyScreen(() => import("@/routes/apps"), "AppsPage");
const BackupsPage = lazyScreen(() => import("@/routes/backups-page"), "BackupsPage");
const EnrollPage = lazyScreen(() => import("@/routes/enroll"), "EnrollPage");
const JoinPage = lazyScreen(() => import("@/routes/join"), "JoinPage");
const RecoverPage = lazyScreen(() => import("@/routes/recover"), "RecoverPage");
const RecoveryKitPage = lazyScreen(() => import("@/routes/recovery-kit"), "RecoveryKitPage");
const ResetPasswordPage = lazyScreen(() => import("@/routes/join"), "ResetPasswordPage");
const RestrictionsPage = lazyScreen(() => import("@/routes/restrictions"), "RestrictionsPage");
const SecurityPage = lazyScreen(() => import("@/routes/security"), "SecurityPage");
const ShopAppPage = lazyScreen(() => import("@/routes/shop"), "ShopAppPage");
const ShopPage = lazyScreen(() => import("@/routes/shop"), "ShopPage");
const SshPage = lazyScreen(() => import("@/routes/ssh"), "SshPage");
const TunnelChangePage = lazyScreen(() => import("@/routes/tunnel-change"), "TunnelChangePage");
const TunnelPage = lazyScreen(() => import("@/routes/tunnel"), "TunnelPage");
const TunnelRepairPage = lazyScreen(() => import("@/routes/tunnel-repair"), "TunnelRepairPage");
const UpdatesPage = lazyScreen(() => import("@/routes/updates-page"), "UpdatesPage");
const UsersPage = lazyScreen(() => import("@/routes/users"), "UsersPage");

function App() {
  const { session } = useSession();
  const { pathname } = useLocation();
  if (session.state === "signed-in" && session.user.legacyAdmin) return <AdminMigration />;
  // First-run setup has its own last steps before the Admin gets here.
  if (session.state === "signed-in" && !session.user.enrolled && pathname !== "/setup") return <EnrollPage />;
  return (
    <Routes>
      {/* Full-screen flows. */}
      <Route path="/sign-in" element={<SignInPage />} />
      <Route path="/app-sign-in" element={<AppSignInPage />} />
      <Route path="/setup" element={<SetupPage />} />
      <Route path="/trust" element={<SetupPage />} />
      <Route
        path="/recovery-kit"
        element={
          <SignedIn>
            <RecoveryKitPage />
          </SignedIn>
        }
      />
      <Route path="/recover" element={<RecoverPage />} />
      <Route path="/join" element={<JoinPage />} />
      <Route path="/reset-password" element={<ResetPasswordPage />} />
      <Route path="/tunnel-repair" element={<TunnelRepairPage />} />
      <Route path="/tunnel-change" element={<TunnelChangePage />} />

      {/* Everything a signed-in User sees, in the shell. */}
      <Route
        element={
          <SignedIn>
            <AppShell />
          </SignedIn>
        }
      >
        <Route index element={<Launcher />} />
        <Route path="settings" element={<SettingsLayout />}>
          <Route index element={<SettingsOverview />} />
          <Route path="backups" element={<BackupsPage />} />
          <Route path="updates" element={<UpdatesPage />} />
          <Route path="alerts" element={<AlertsPage />} />
          <Route path="apps" element={<AppsPage />} />
          <Route path="apps/:id" element={<AppPage />} />
          <Route path="shop" element={<ShopPage />} />
          <Route path="shop/:id" element={<ShopAppPage />} />
          <Route path="users" element={<UsersPage />} />
          <Route path="restrictions" element={<RestrictionsPage />} />
          <Route path="tunnel" element={<TunnelPage />} />
          <Route path="ssh" element={<SshPage />} />
          <Route path="*" element={<Navigate to="/settings" replace />} />
        </Route>
        <Route path="security" element={<SecurityPage />} />
      </Route>

      <Route path="*" element={<NotFound />} />
    </Routes>
  );
}

createRoot(document.getElementById("root")!).render(
  <React.StrictMode>
    <SessionProvider>
      <BrowserRouter>
        <React.Suspense fallback={<Loading />}>
          <App />
        </React.Suspense>
      </BrowserRouter>
    </SessionProvider>
  </React.StrictMode>,
);
