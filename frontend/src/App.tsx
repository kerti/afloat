import { lazy, Suspense } from "react";
import { Navigate, Route, Routes } from "react-router";
import { AppearanceProvider } from "@/lib/appearance";
import { RequireSession } from "@/components/RequireSession";
import { Toaster } from "@/components/ui/sonner";
import { UpdatePrompt } from "@/components/UpdatePrompt";
import { routes } from "@/lib/routes";
import { HomePage } from "@/pages/HomePage";
import { AuthCard } from "@/components/AuthCard";
import { Loading } from "@/components/states";

// Home is what the app opens on and stays in the entry chunk; every other
// screen is fetched when first visited (precached by the service worker, so
// offline is unchanged).
const BudgetPage = lazy(() =>
  import("@/pages/BudgetPage").then((m) => ({ default: m.BudgetPage })),
);
const CapturePage = lazy(() =>
  import("@/pages/CapturePage").then((m) => ({ default: m.CapturePage })),
);
const EditExpensePage = lazy(() =>
  import("@/pages/EditExpensePage").then((m) => ({ default: m.EditExpensePage })),
);
const ExpensesPage = lazy(() =>
  import("@/pages/ExpensesPage").then((m) => ({ default: m.ExpensesPage })),
);
const RecycleBinPage = lazy(() =>
  import("@/pages/RecycleBinPage").then((m) => ({ default: m.RecycleBinPage })),
);
const JoinPage = lazy(() => import("@/pages/JoinPage").then((m) => ({ default: m.JoinPage })));
const LoginPage = lazy(() => import("@/pages/LoginPage").then((m) => ({ default: m.LoginPage })));
const OnboardingPage = lazy(() =>
  import("@/pages/OnboardingPage").then((m) => ({ default: m.OnboardingPage })),
);
const RegisterPage = lazy(() =>
  import("@/pages/RegisterPage").then((m) => ({ default: m.RegisterPage })),
);
const SettingsPage = lazy(() =>
  import("@/pages/SettingsPage").then((m) => ({ default: m.SettingsPage })),
);
const SettingsProfilePage = lazy(() =>
  import("@/pages/SettingsPage").then((m) => ({ default: m.SettingsProfilePage })),
);
const SettingsSignInPage = lazy(() =>
  import("@/pages/SettingsPage").then((m) => ({ default: m.SettingsSignInPage })),
);
const SettingsMailPage = lazy(() =>
  import("@/pages/SettingsPage").then((m) => ({ default: m.SettingsMailPage })),
);
const SettingsHouseholdPage = lazy(() =>
  import("@/pages/SettingsPage").then((m) => ({ default: m.SettingsHouseholdPage })),
);
const SettingsMembersPage = lazy(() =>
  import("@/pages/SettingsPage").then((m) => ({ default: m.SettingsMembersPage })),
);
const SettingsPocketsPage = lazy(() =>
  import("@/pages/SettingsPage").then((m) => ({ default: m.SettingsPocketsPage })),
);
const SettingsBackupsPage = lazy(() =>
  import("@/pages/SettingsPage").then((m) => ({ default: m.SettingsBackupsPage })),
);
const SettingsOffsitePage = lazy(() =>
  import("@/pages/SettingsPage").then((m) => ({ default: m.SettingsOffsitePage })),
);

export function App() {
  return (
    <AppearanceProvider>
      <Suspense
        fallback={
          <AuthCard>
            <Loading />
          </AuthCard>
        }
      >
        <Routes>
          <Route path={routes.login} element={<LoginPage />} />
          <Route path={routes.register} element={<RegisterPage />} />
          <Route path={routes.join} element={<JoinPage />} />
          <Route path={routes.onboarding} element={<OnboardingPage />} />
          <Route
            path={routes.home}
            element={<RequireSession>{(me) => <HomePage me={me} />}</RequireSession>}
          />
          <Route
            path={routes.settings}
            element={<RequireSession>{(me) => <SettingsPage me={me} />}</RequireSession>}
          />
          <Route
            path={routes.settingsProfile}
            element={<RequireSession>{(me) => <SettingsProfilePage me={me} />}</RequireSession>}
          />
          <Route
            path={routes.settingsSignIn}
            element={<RequireSession>{(me) => <SettingsSignInPage me={me} />}</RequireSession>}
          />
          <Route
            path={routes.settingsMail}
            element={<RequireSession>{(me) => <SettingsMailPage me={me} />}</RequireSession>}
          />
          <Route
            path={routes.settingsHousehold}
            element={<RequireSession>{(me) => <SettingsHouseholdPage me={me} />}</RequireSession>}
          />
          <Route
            path={routes.settingsMembers}
            element={<RequireSession>{(me) => <SettingsMembersPage me={me} />}</RequireSession>}
          />
          <Route
            path={routes.settingsPockets}
            element={<RequireSession>{() => <SettingsPocketsPage />}</RequireSession>}
          />
          <Route
            path={routes.settingsBackups}
            element={<RequireSession>{(me) => <SettingsBackupsPage me={me} />}</RequireSession>}
          />
          <Route
            path={routes.settingsOffsite}
            element={<RequireSession>{(me) => <SettingsOffsitePage me={me} />}</RequireSession>}
          />
          <Route
            path={routes.budget}
            element={<RequireSession>{(me) => <BudgetPage me={me} />}</RequireSession>}
          />
          <Route
            path={routes.capture}
            element={<RequireSession>{(me) => <CapturePage me={me} />}</RequireSession>}
          />
          <Route
            path={routes.expenses}
            element={<RequireSession>{(me) => <ExpensesPage me={me} />}</RequireSession>}
          />
          <Route
            path={routes.recycleBin}
            element={<RequireSession>{(me) => <RecycleBinPage me={me} />}</RequireSession>}
          />
          <Route
            path={routes.expensePattern}
            element={<RequireSession>{(me) => <EditExpensePage me={me} />}</RequireSession>}
          />
          <Route path="*" element={<Navigate to={routes.home} replace />} />
        </Routes>
      </Suspense>
      <UpdatePrompt />
      <Toaster />
    </AppearanceProvider>
  );
}
