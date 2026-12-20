/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

import { AppShell, Box, NotificationPanel } from '@wso2/oxygen-ui';
import { Bell } from '@wso2/oxygen-ui-icons-react';
import { Fragment, Suspense, useMemo } from 'react';

import { useInvalidateApiPortals } from '../../api/resources/apiPortals';
import { useInvalidateGateways } from '../../api/resources/gateways';
import { useInvalidateApiDeployments } from '../../api/resources/restApis';
import { Outlet, useLocation, useNavigate } from 'react-router-dom';

import { getBillingOrganization } from '../../billing/organization';
import { AppPage } from '../../components/AppPage';
import ReadOnlyBanner from '../../components/common/ReadOnlyBanner';
import { ErrorBoundary } from '../../components/errors/ErrorBoundary';
import { PageErrorFallback, SidebarErrorFallback } from '../../components/errors/ErrorFallback';
import { LoadingState } from '../../components/StateViews';
import { runtimeConfig } from '../../config/runtime';
import { useAuth } from '../../contexts/auth/AuthProvider';
import { useTrackFeatureByName } from '../../featureUsage';
import { useDocumentTitle } from '../../hooks/useDocumentTitle';
import { useResourceLimits } from '../../hooks/useResourceLimits';
import { usePageTitle } from '../../navigation/usePageTitle';
import { useConsoleScope } from '../../scope/ConsoleScopeProvider';
import { useNotifications } from '../../components/Notifications';
import { APP_GATE_SLOT, type ApiControlPlaneAppGate } from '../../extensions';
import {
  extensionApiFetch,
  PortProvider,
  type CloudHostPort,
  type InvalidatableResource,
} from '../../hostPort';
import { useSlot } from '../../slots';
import { usePermissions } from '../../permissions';
import { AppHeader } from './AppHeader';
import { AppSidebar } from './AppSidebar';
import { FormattedMessage } from 'react-intl';

/** Expanded width of the left navigation, in pixels. Oxygen UI's own default is 250. */
const SIDEBAR_WIDTH = 280;

export default function AppLayout() {
  const navigate = useNavigate();
  const location = useLocation();
  const { params } = useConsoleScope();
  const { notify } = useNotifications();
  const { hasScope } = usePermissions();
  const trackFeature = useTrackFeatureByName();

  // Every page inside the shell gets its tab title from here, so a new route
  // is named by its sidebar entry without touching the page itself.
  useDocumentTitle(usePageTitle());

  // Read rather than owned here: ResourceLimitsProvider sits above this
  // component (App.tsx) so the value can ride the Port. A cloud extension
  // mounted on `app.gate` supplies the numbers through `resourceLimits.set`;
  // this portal only carries them, and with no such extension every field
  // stays at its inert default.
  const {
    canCreate,
    limitMessage,
    setResourceLimits,
    refresh,
    refreshSignal,
    readOnly,
    readOnlyMessage,
    readOnlyBanner,
    setReadOnly,
  } = useResourceLimits();
  const auth = useAuth();

  const resourceLimits = useMemo(
    () => ({
      canCreate,
      limitMessage,
      set: setResourceLimits,
      refresh,
      refreshSignal,
      readOnly,
      readOnlyMessage,
      readOnlyBanner,
      setReadOnly,
    }),
    [
      canCreate,
      limitMessage,
      readOnly,
      readOnlyBanner,
      readOnlyMessage,
      refresh,
      refreshSignal,
      setReadOnly,
      setResourceLimits,
    ]
  );

  // Headless policy entries. They render nothing; mounting them is what runs
  // them, and the one that matters today is the entitlement supplier that
  // fills `resourceLimits`. Empty in any deployment registering no extension.
  const appGates = useSlot<ApiControlPlaneAppGate>(APP_GATE_SLOT);

  // An extension writing through its own client cannot reach this cache, so it
  // names what changed and the host maps that to the resource's invalidation
  // hook, which clears the whole org root: a create or delete moves counts
  // and pagination elsewhere too.
  const invalidateGateways = useInvalidateGateways();
  const invalidateApiPortals = useInvalidateApiPortals();
  const invalidateApiDeployments = useInvalidateApiDeployments();
  const resources = useMemo(
    () => ({
      invalidate: (resource: InvalidatableResource) => {
        if (resource === 'gateways') invalidateGateways();
        else if (resource === 'apiDeployments') invalidateApiDeployments();
        else invalidateApiPortals();
      },
    }),
    [invalidateGateways, invalidateApiPortals, invalidateApiDeployments]
  );

  // Built once per render from this portal's own hooks, then handed down as
  // a plain value to every extension's `render(port)` — see `hostPort.tsx`
  // for why this crosses the api-platform/apim-saas seam as a value, not a
  // shared context object.
  const port: CloudHostPort = {
    orgHandle: params.orgHandle ?? '',
    orgId: auth.user?.org?.handle === params.orgHandle ? auth.user?.org?.id || undefined : undefined,
    projectHandle: params.projectHandler,
    apiHandle: params.apiHandler,
    navigate,
    notify,
    apiFetch: extensionApiFetch,
    billing: { organization: getBillingOrganization },
    gatewayVersions: runtimeConfig.gatewayVersions,
    // Only an explicitly configured host: the console's own fallback can be `localhost`, which
    // is no address for a gateway running somewhere else to dial.
    gatewayControlPlaneHost: runtimeConfig.gatewayControlPlaneHostOverride || undefined,
    resourceLimits,
    resources,
    // Answered by this console's own permission layer (exact any-of over the
    // session's scopes; allowed while the session loads and in permissive mode),
    // so a cloud control disables under the conditions a built-in one does.
    permissions: { canAny: (scopes) => scopes.some(hasScope) },
    user: auth.user ? { email: auth.user.email, name: auth.user.name } : undefined,
    // A cloud page that replaces a built-in one (Gateways, Deploy) reports the
    // same features, so they reach Moesif whichever page the deployment shows.
    trackFeature,
  };

  return (
    <PortProvider value={port}>
      <AppShell initialCollapsed={false} collapseOnSelectOnMobile sidebarWidth={SIDEBAR_WIDTH}>
        <AppShell.Navbar>
          <AppHeader />
        </AppShell.Navbar>

        <AppShell.Sidebar>
          {/* Keep this outside <Sidebar> so Sidebar.Category can inspect children */}
          <ErrorBoundary fallback={() => <SidebarErrorFallback />} resetKeys={[location.pathname]}>
            <AppSidebar />
          </ErrorBoundary>
        </AppShell.Sidebar>

        <AppShell.Main>
          {/* `AppShell.Main` is a fragment, and the shell's own Box is a ROW
            flex container. With one child that never showed; a second would
            sit beside the page at half width. Stack explicitly, hand the
            shell one item. */}
          <Box
            sx={{
              display: 'flex',
              flex: 1,
              flexDirection: 'column',
              // So a wide page scrolls inside itself rather than stretching
              // this column past the viewport.
              minHeight: 0,
              minWidth: 0,
            }}
          >
            {/* Headless — each returns null. Mounted inside PortProvider so a
              gate receives the live Port, and inside the shell so it runs on
              every in-shell route. */}
            {appGates.map((gate) => (
              <Fragment key={gate.id}>{gate.render(port)}</Fragment>
            ))}

            {/* Above the page, below the header: a user meeting a page of
              disabled controls needs the one sentence that explains why. The
              content is the supplier's own markup; this portal writes none of
              it. Never rendered when nothing reports read-only. */}
            {readOnly && <ReadOnlyBanner content={readOnlyBanner ?? readOnlyMessage} />}

          {/* Pages render their own container (`AppPage`, or `PageContent`
            directly), so the shell adds none and a page owns its width and
            padding. The fallbacks stand in for a page, so they bring one of
            their own. */}
            {/* No bottom or side padding: the footer is the last thing in the page,
              and Oxygen's `plain` footer puts its divider one sidebar-footer row
              up from its own bottom edge and insets it by its own padding, so it
              only lines up with the sidebar's divider (and with Oxygen's
              `PageContent` footer story) when it spans the shell flush with its
              bottom. Pages keep their own padding through `PageContent`. */}
            <Box sx={{ flex: 1, minWidth: 0, width: '100%', pt: 1, px: 0, pb: 0 }}>
              {/* Error boundary scoped to routed page only; resets on pathname change */}
              <ErrorBoundary
                fallback={(error, reset) => <PageErrorFallback error={error} reset={reset} />}
                resetKeys={[location.pathname]}
              >
                <Suspense
                  fallback={
                    <AppPage>
                      <LoadingState label="Loading" />
                    </AppPage>
                  }
                >
                  <Outlet />
                </Suspense>
              </ErrorBoundary>
            </Box>
          </Box>
        </AppShell.Main>

        <AppShell.NotificationPanel>
          <NotificationPanel>
            <NotificationPanel.Header>
              <NotificationPanel.HeaderIcon>
                <Bell size={18} />
              </NotificationPanel.HeaderIcon>
              <NotificationPanel.HeaderTitle>
                <FormattedMessage
                  id="appLayout.notificationPanel.headerTitle"
                  defaultMessage="Notifications"
                  description="Header title for the notification panel"
                />
              </NotificationPanel.HeaderTitle>
              <NotificationPanel.HeaderClose />
            </NotificationPanel.Header>
            <NotificationPanel.EmptyState message="You're all caught up." />
          </NotificationPanel>
        </AppShell.NotificationPanel>
      </AppShell>
    </PortProvider>
  );
}
