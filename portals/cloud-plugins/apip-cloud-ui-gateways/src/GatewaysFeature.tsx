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

import { useCallback, useEffect, useMemo, useRef, useState, type FC, type ReactNode } from 'react';
import { Alert, Box, PageContent, PageTitle } from '@wso2/oxygen-ui';
import { ChoreoLoader } from './components/ChoreoLoader';
import GatewayForm from './GatewayForm';
import GatewayOverview from './components/GatewayOverview';
import GatewaysList from './GatewaysList';
import UnexpectedErrorState from './components/UnexpectedErrorState';
import { createGatewaysClient } from './gatewaysApi';
import { CONTROL_PLANE_HOST_PLACEHOLDER } from './components/GatewaySetupSteps';
import { createSelfHostedGatewaysClient } from './selfHostedGatewaysApi';
import type { AIWorkspaceHostPort } from './hostPort';
import { GATEWAY_ADD_OPEN, GATEWAY_DELETE_CLICK, GATEWAY_REGISTER_CLICK, GATEWAY_UPDATE_CLICK } from './featureUsage';
import { GATEWAY_OPERATIONS, permissionsOf } from './permissions';
import { hostingBlocked } from './utils/limits';
import type {
  Environment,
  Gateway,
  GatewayHosting,
  GatewayInput,
  GatewayType,
  SelfHostedGatewayInput,
} from './types';

export type GatewaysFeatureProps = {
  port: AIWorkspaceHostPort;
  /**
   * The gateway types this host lets a user create, in the order they are
   * offered. Each host declares its own set — the API console offers API and
   * event gateways, while the AI workspace only ever creates AI gateways and so
   * shows no type picker at all. Required rather than defaulted so a new host
   * has to state which kinds of gateway it is for.
   */
  gatewayTypes: GatewayType[];
  /** Content of a gateway's Policies tab; the tab shows a placeholder without it. */
  renderPolicies?: (gatewayId: string) => ReactNode;
};

/**
 * The extension's `render(port)` result: a self-contained list/create/edit flow
 * that switches view with local state rather than nested routes (so the plugin
 * never depends on the host's router instance — the same shape as the pipelines
 * feature). It owns the data: it loads `/managed-gateways`,
 * `/self-hosted-gateways` (see `selfHostedGatewaysApi`) and `/environments`
 * through the host-injected `apiFetch` and feeds the
 * presentational list/form.
 */
/**
 * How often the list re-reads gateway status while a gateway is still coming up.
 * A newly created gateway is inactive until its data-plane gateway finishes
 * provisioning and its controller dials in, which takes tens of seconds — long
 * enough that without this the user has to reload the page to see it go active.
 */
const STATUS_POLL_INTERVAL_MS = 5000;

const GatewaysFeature: FC<GatewaysFeatureProps> = ({ port, gatewayTypes, renderPolicies }) => {
  const { apiFetch, notify, resourceLimits } = port;
  const permissions = permissionsOf(port);
  const client = useMemo(() => createGatewaysClient(apiFetch), [apiFetch]);
  const selfHostedClient = useMemo(() => createSelfHostedGatewaysClient(apiFetch), [apiFetch]);

  // What the signed-in user may be offered, from the scopes each operation
  // accepts. The server still decides; this keeps the page from offering a call
  // it would refuse, and from making one it knows will be refused.
  const canList = permissions.canAny(GATEWAY_OPERATIONS.ListManagedGateways);
  const canReadEnvironments = permissions.canAny(GATEWAY_OPERATIONS.ListEnvironments);
  // A gateway is created into an environment, so the form needs the list to
  // offer one: without it Add Gateway could only open a form that cannot be
  // submitted.
  const canCreate =
    permissions.canAny(GATEWAY_OPERATIONS.CreateManagedGateway) && canReadEnvironments;
  const canUpdate = permissions.canAny(GATEWAY_OPERATIONS.UpdateManagedGateway);
  const canManageTokens = permissions.canAny(GATEWAY_OPERATIONS.CreateGatewayToken);
  const canDelete = permissions.canAny(GATEWAY_OPERATIONS.DeleteManagedGateway);
  const canReadConfiguration = permissions.canAny(GATEWAY_OPERATIONS.GetManagedGatewayConfiguration);
  const canWriteConfiguration = permissions.canAny(
    GATEWAY_OPERATIONS.UpdateManagedGatewayConfiguration
  );

  // The hosting the empty state's button asked for; null when Add Gateway was used.
  const [initialHosting, setInitialHosting] = useState<GatewayHosting | null>(null);
  const [view, setView] = useState<'list' | 'create' | 'edit' | 'view'>('list');
  const [editingGatewayId, setEditingGatewayId] = useState<string | null>(null);
  const [viewingGatewayId, setViewingGatewayId] = useState<string | null>(null);
  // The token minted with a just-registered gateway, handed to its setup view; null otherwise.
  const [setupToken, setSetupToken] = useState<string | null>(null);
  // A create or edit form opened before its scope was lost (a token refresh can
  // drop one mid-session) goes back to the list rather than staying submittable.
  const formPermitted = view === 'edit' ? canUpdate : view === 'create' ? canCreate : true;
  useEffect(() => {
    if (formPermitted) return;
    setView('list');
    setEditingGatewayId(null);
  }, [formPermitted]);
  const [gateways, setGateways] = useState<Gateway[]>([]);
  const [environments, setEnvironments] = useState<Environment[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  // Guards against a save being issued twice (the form also disables its button).
  const submittingRef = useRef(false);
  const deletingRef = useRef(false);
  // Refreshes are fired from several places (mount, after save, after each
  // delete) and can overlap. Only the newest one may write state, or a slower
  // earlier response could land last and restore a gateway that was deleted
  // since.
  const loadSeqRef = useRef(0);

  // `silent` is for the status poll below: it must not show the spinner or
  // replace the list with an error page, so it only ever writes fresh data.
  const load = useCallback(
    async ({ silent = false }: { silent?: boolean } = {}) => {
      if (!canList) {
        if (!silent) setLoading(false);
        return;
      }
      const seq = ++loadSeqRef.current;
      if (!silent) {
        setLoading(true);
        setError(null);
      }
      try {
        // The two kinds of gateway come from different resources, so one failing must not hide
        // the other: each list is read on its own and only a failure of both is an error.
        const [managedResult, selfHostedResult, environmentResult] = await Promise.allSettled([
          client.listGateways(gatewayTypes),
          selfHostedClient.listGateways(gatewayTypes),
          // Only asked for when the user may read environments: without them the
          // list shows a gateway's raw environment id, which beats a 403 for the page.
          canReadEnvironments ? client.listEnvironments() : Promise.resolve<Environment[]>([]),
        ]);
        if (seq !== loadSeqRef.current) return;
        if (environmentResult.status === 'rejected') throw environmentResult.reason;
        if (managedResult.status === 'rejected' && selfHostedResult.status === 'rejected') {
          throw managedResult.reason;
        }
        // A list that failed keeps what was last loaded for its kind, rather than emptying it.
        setGateways((previous) => [
          ...(managedResult.status === 'fulfilled'
            ? managedResult.value
            : previous.filter((gateway) => gateway.hosting === 'managed')),
          ...(selfHostedResult.status === 'fulfilled'
            ? selfHostedResult.value
            : previous.filter((gateway) => gateway.hosting === 'self-hosted')),
        ]);
        setEnvironments(environmentResult.value);
        if (!silent && (managedResult.status === 'rejected' || selfHostedResult.status === 'rejected')) {
          notify(
            `${managedResult.status === 'rejected' ? 'Cloud' : 'Self-hosted'} gateways could not be loaded.`,
            'warning'
          );
        }
        // Any load that reaches fresh data clears a previous failure.
        setError(null);
      } catch (loadError) {
        if (seq !== loadSeqRef.current) return;
        // A failed poll is left silent: the list already on screen stays, and
        // the next tick may well succeed. Only a foreground load reports.
        if (!silent) {
          setError(loadError instanceof Error ? loadError.message : 'Unable to load gateways.');
        }
      } finally {
        if (!silent && seq === loadSeqRef.current) setLoading(false);
      }
    },
    [canList, canReadEnvironments, client, selfHostedClient, gatewayTypes, notify]
  );

  useEffect(() => {
    void load();
  }, [load]);

  // A host only ever manages its own kinds of gateway: the AI workspace shows AI
  // gateways and their default, the publisher shows regular and event ones and
  // theirs. Filtering here rather than in the list keeps the count, the status
  // poll and the default badge consistent with what is on screen — the default is
  // marked per type, so an AI default is meaningless in the publisher's view.
  const visibleGateways = useMemo(
    () => gateways.filter((gateway) => gatewayTypes.includes(gateway.type)),
    [gateways, gatewayTypes]
  );

  // Poll only while there is something to wait for: a gateway that is not yet
  // active, or one still being deleted. Once they are all active the interval is
  // torn down, so a settled list costs nothing. Creating another gateway makes
  // this true again and the poll restarts. Deliberately keyed on the boolean, not
  // on `gateways`, so a poll's own result does not reset the interval.
  const awaitingStatus = visibleGateways.some((gateway) => gateway.status !== 'active');

  useEffect(() => {
    if (view !== 'list' || !awaitingStatus) return undefined;
    const timer = window.setInterval(() => {
      // Skip a tick mid-write: the create/delete paths refresh on their own, and
      // the in-flight request would race this one for the newest sequence.
      if (submittingRef.current || deletingRef.current) return;
      void load({ silent: true });
    }, STATUS_POLL_INTERVAL_MS);
    return () => window.clearInterval(timer);
  }, [view, awaitingStatus, load]);

  const submitGateway = useCallback(
    async (input: GatewayInput, gatewayId?: string): Promise<boolean> => {
      if (submittingRef.current) return false;
      submittingRef.current = true;
      try {
        if (gatewayId) {
          await client.updateGateway(gatewayId, input);
          notify(`Gateway "${input.name}" updated.`, 'success');
        } else {
          await client.createGateway(input);
          notify(`Gateway "${input.name}" created.`, 'success');
          // A create consumes quota; an edit does not.
          resourceLimits?.refresh();
          port.resources?.invalidate('gateways');
        }
        await load();
        return true;
      } catch (submitError) {
        notify(
          submitError instanceof Error ? submitError.message : 'Unable to save the gateway.',
          'error'
        );
        return false;
      } finally {
        submittingRef.current = false;
      }
    },
    [client, load, notify, port, resourceLimits]
  );

  /**
   * The self-hosted path, mirroring `submitGateway` but against
   * `selfHostedClient` (`/self-hosted-gateways`). A freshly created gateway opens
   * on its setup steps with the registration token minted for it; reconfiguring
   * there revokes that one.
   */
  const submitSelfHostedGateway = useCallback(
    async (input: SelfHostedGatewayInput, gatewayId?: string): Promise<'saved' | 'opened' | 'failed'> => {
      if (submittingRef.current) return 'failed';
      submittingRef.current = true;
      try {
        if (gatewayId) {
          await selfHostedClient.updateGateway(gatewayId, input);
          notify(`Gateway "${input.name}" updated.`, 'success');
          await load();
          return 'saved';
        }
        const { gateway: created, token } = await selfHostedClient.createGateway(input);
        notify(`Self-hosted gateway "${input.name}" registered.`, 'success');
        await load();
        // Open the new gateway's setup steps with the token minted for it, so the
        // administrator can connect it straight away instead of generating another one.
        setViewingGatewayId(created.id);
        setSetupToken(token);
        setView('view');
        setEditingGatewayId(null);
        // A self-hosted gateway consumes the same quota as a managed one.
        resourceLimits?.refresh();
        port.resources?.invalidate('gateways');
        return 'opened';
      } catch (submitError) {
        notify(
          submitError instanceof Error ? submitError.message : 'Unable to save the gateway.',
          'error'
        );
        return 'failed';
      } finally {
        submittingRef.current = false;
      }
    },
    [selfHostedClient, load, notify, port, resourceLimits]
  );

  const removeGateway = useCallback(
    async (id: string, name: string) => {
      // One delete at a time: the confirm dialog closes on confirm, so a second
      // gateway can otherwise be deleted while the first is still in flight.
      if (deletingRef.current) return;
      deletingRef.current = true;
      const target = gateways.find((candidate) => candidate.id === id);
      // The confirmed click, before the request: whether it succeeds is the
      // server's to report.
      if (target) port.trackFeature?.(GATEWAY_DELETE_CLICK, { gateway_hosting: target.hosting });
      try {
        // A gateway torn down in the background stays listed as deleting, and the
        // status poll drops it once it is gone.
        let deletionPending = false;
        if (target?.hosting === 'self-hosted') {
          await selfHostedClient.deleteGateway(id);
          notify(`Gateway "${name}" deleted.`, 'success');
        } else {
          const { pending } = await client.deleteGateway(id);
          deletionPending = pending;
          if (pending) {
            notify(`Gateway "${name}" is being deleted.`, 'info');
          } else {
            notify(`Gateway "${name}" deleted.`, 'success');
          }
        }
        // Drop the row now: if the reload of its kind fails, that kind keeps what was last loaded,
        // and the deleted gateway would otherwise stay listed.
        if (!deletionPending) setGateways((previous) => previous.filter((gateway) => gateway.id !== id));
        await load();
        // Frees quota. Fired when pending too — teardown is already under way.
        resourceLimits?.refresh();
        // The host caches gateway counts and cannot see this write.
        port.resources?.invalidate('gateways');
      } catch (deleteError) {
        notify(
          deleteError instanceof Error ? deleteError.message : 'Unable to delete the gateway.',
          'error'
        );
      } finally {
        deletingRef.current = false;
      }
    },
    [client, selfHostedClient, gateways, load, notify, port, resourceLimits]
  );

  if (!canList) {
    return (
      <PageContent fullWidth>
        <PageTitle sx={{ mb: 3 }}>
          <PageTitle.Header>Gateways</PageTitle.Header>
        </PageTitle>
        <Alert severity="warning">You don&apos;t have permission to view gateways.</Alert>
      </PageContent>
    );
  }

  if (loading) {
    return (
      <ChoreoLoader />
    );
  }

  if (error) {
    return (
      <UnexpectedErrorState
        description="We couldn't load your gateways. This is usually temporary - try again in a moment."
        detail={error}
        onRetry={() => void load()}
      />
    );
  }

  if (view === 'create' || view === 'edit') {
    // The form's Add or Save click, once the form has accepted it: registering a
    // gateway on create, updating one on edit, as on the built-in Gateways page.
    const reportSubmit = (hosting: GatewayHosting, type: GatewayType) => {
      if (view === 'edit') port.trackFeature?.(GATEWAY_UPDATE_CLICK, { gateway_type: type });
      else port.trackFeature?.(GATEWAY_REGISTER_CLICK, { gateway_hosting: hosting, gateway_type: type });
    };
    const editingGateway =
      view === 'edit' ? visibleGateways.find((gateway) => gateway.id === editingGatewayId) : undefined;
    return (
      <GatewayForm
        mode={view}
        gateway={editingGateway}
        types={gatewayTypes}
        gateways={visibleGateways}
        environments={environments}
        gatewayVersions={port.gatewayVersions}
        initialHosting={initialHosting}
        hostingBlocked={hostingBlocked(port)}
        onBack={() => {
          setView('list');
          setEditingGatewayId(null);
        }}
        onSubmit={async (input) => {
          // Rechecked here, not only when the form opened: the scope can be lost
          // while it is open, before the effect above has closed it.
          if (!formPermitted) return;
          reportSubmit('managed', input.type);
          const saved = await submitGateway(input, view === 'edit' ? editingGatewayId ?? undefined : undefined);
          if (saved) {
            setView('list');
            setEditingGatewayId(null);
          }
        }}
        onSubmitSelfHosted={async (input) => {
          if (!formPermitted) return;
          reportSubmit('self-hosted', input.type);
          const saved = await submitSelfHostedGateway(
            input,
            view === 'edit' ? editingGatewayId ?? undefined : undefined
          );
          if (saved === 'saved') {
            setView('list');
            setEditingGatewayId(null);
          }
        }}
      />
    );
  }

  // A viewed gateway that is gone (deleted elsewhere, or a stale link) falls
  // through to the list below rather than rendering an overview for nothing.
  const viewedGateway =
    view === 'view' ? visibleGateways.find((gateway) => gateway.id === viewingGatewayId) : undefined;
  if (viewedGateway) {
    const environmentNames = new Map(environments.map((environment) => [environment.id, environment.name]));
    return (
      <GatewayOverview
        key={viewedGateway.id}
        gateway={viewedGateway}
        initialRegistrationToken={setupToken}
        environmentNames={environmentNames}
        controlPlaneHost={port.controlPlaneHost ?? CONTROL_PLANE_HOST_PLACEHOLDER}
        gatewayVersions={port.gatewayVersions}
        onBack={() => {
          setView('list');
          setViewingGatewayId(null);
          setSetupToken(null);
        }}
        onEditClick={(gatewayId) => {
          setEditingGatewayId(gatewayId);
          setView('edit');
        }}
        onHasActiveRegistrationToken={selfHostedClient.hasActiveToken}
        onGenerateRegistrationToken={selfHostedClient.generateToken}
        onReconfigureRegistrationToken={selfHostedClient.reconfigureToken}
        notify={notify}
        canManageTokens={canManageTokens}
        canEdit={canUpdate}
        renderPolicies={renderPolicies}
        trackFeature={port.trackFeature}
        moesifAnalytics={port.moesifAnalytics}
      />
    );
  }

  return (
    <GatewaysList
      gateways={visibleGateways}
      environments={environments}
      port={port}
      canCreate={canCreate}
      canUpdate={canUpdate}
      canDelete={canDelete}
      canReadConfiguration={canReadConfiguration}
      canWriteConfiguration={canWriteConfiguration}
      onAddClick={(entryPoint, hosting) => {
        // The first step of the add-gateway funnel; Add API Gateway on the form
        // (GATEWAY_REGISTER_CLICK) is the last.
        port.trackFeature?.(GATEWAY_ADD_OPEN, {
          entry_point: entryPoint,
          ...(hosting ? { gateway_hosting: hosting } : {}),
        });
        setInitialHosting(hosting ?? null);
        setView('create');
      }}
      onEditClick={(gatewayId) => {
        setEditingGatewayId(gatewayId);
        setView('edit');
      }}
      onViewClick={(gatewayId) => {
        // The token belongs to the gateway just registered, not to whichever one is opened next.
        setSetupToken(null);
        setViewingGatewayId(gatewayId);
        setView('view');
      }}
      onDelete={removeGateway}
    />
  );
};

export default GatewaysFeature;
