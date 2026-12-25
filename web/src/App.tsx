import { lazy, Suspense } from "react";
import type { ReactNode } from "react";
import { Navigate, Route, Routes, useLocation } from "react-router-dom";
import { useMe, useSetupStatus } from "./session";
import { ErrorNote, Loading } from "./ui/core";
import { Logo } from "./ui/Icon";
import { SecurityGate } from "./Security";
import { Shell } from "./Shell";
import { SignIn, Welcome } from "./screens/Auth";
import { EnrollPage } from "./screens/EnrollPage";
import { Dashboard } from "./screens/Dashboard";
import { SetupGuidePage, SetupHome } from "./screens/Setup";
import { DevicesPage } from "./screens/Devices";
import { DevicePage } from "./screens/Device";
import { GroupPage, GroupsPage } from "./screens/Groups";
import { PeoplePage, PersonPage, TeamPage, TeamsPage } from "./screens/People";
import { PoliciesPage } from "./screens/Policies";
import { PolicyPage } from "./screens/PolicyEditor";
import { EnrollmentPage } from "./screens/Enrollment";
import { ScriptsPage } from "./screens/Scripts";
import { AppPage, AppsPage } from "./screens/Apps";
import { AuditPage, CommandsPage, SoftwarePage } from "./screens/Lists";
import { SettingsPage } from "./screens/Settings";
import { NotFound } from "./screens/NotFound";

// Only in development builds: a preview of every guide block.
const DevGuide = import.meta.env.DEV ? lazy(() => import("./screens/DevGuide")) : null;

function Splash({ children }: { children?: ReactNode }) {
  return (
    <div className="splash">
      <Logo size={44} />
      {children ?? <Loading label="Starting" />}
    </div>
  );
}

/** Sends first-time visitors to the welcome screen and signed-out ones to sign in, then back. */
function RequireAuth({ children }: { children: ReactNode }) {
  const status = useSetupStatus();
  const me = useMe();
  const loc = useLocation();
  if (status.isError) {
    return (
      <Splash>
        <ErrorNote error={status.error} retry={() => void status.refetch()} />
      </Splash>
    );
  }
  if (status.isPending) return <Splash />;
  if (!status.data.initialized) return <Navigate to="/welcome" replace />;
  if (me.isError) {
    return (
      <Splash>
        <ErrorNote error={me.error} retry={() => void me.refetch()} />
      </Splash>
    );
  }
  if (me.isPending) return <Splash />;
  if (!me.data) {
    const next = loc.pathname + loc.search;
    return <Navigate to={next && next !== "/" ? `/signin?next=${encodeURIComponent(next)}` : "/signin"} replace />;
  }
  return <SecurityGate key={me.data.id}>{children}</SecurityGate>;
}

export function App() {
  return (
    <Routes>
      <Route path="/enroll/:secret" element={<EnrollPage />} />
      <Route path="/welcome" element={<Welcome />} />
      <Route path="/signin" element={<SignIn />} />
      <Route
        element={
          <RequireAuth>
            <Shell />
          </RequireAuth>
        }
      >
        <Route index element={<Dashboard />} />
        <Route path="setup" element={<SetupHome />} />
        <Route path="setup/:guideId" element={<SetupGuidePage />} />
        <Route path="devices" element={<DevicesPage />} />
        <Route path="devices/:id" element={<DevicePage />} />
        <Route path="people" element={<PeoplePage />} />
        <Route path="people/teams" element={<TeamsPage />} />
        <Route path="people/teams/:id" element={<TeamPage />} />
        <Route path="people/:id" element={<PersonPage />} />
        <Route path="groups" element={<GroupsPage />} />
        <Route path="groups/:id" element={<GroupPage />} />
        <Route path="policies" element={<PoliciesPage />} />
        <Route path="policies/:id" element={<PolicyPage />} />
        <Route path="enrollment" element={<EnrollmentPage />} />
        <Route path="scripts" element={<ScriptsPage />} />
        <Route path="apps" element={<AppsPage />} />
        <Route path="apps/:appId" element={<AppPage />} />
        <Route path="software" element={<SoftwarePage />} />
        <Route path="commands" element={<CommandsPage />} />
        <Route path="audit" element={<AuditPage />} />
        <Route path="settings" element={<Navigate to="/settings/general" replace />} />
        <Route path="settings/:tab" element={<SettingsPage />} />
        {DevGuide ? (
          <Route
            path="dev/guide"
            element={
              <Suspense fallback={<Loading />}>
                <DevGuide />
              </Suspense>
            }
          />
        ) : null}
        <Route path="*" element={<NotFound />} />
      </Route>
    </Routes>
  );
}
