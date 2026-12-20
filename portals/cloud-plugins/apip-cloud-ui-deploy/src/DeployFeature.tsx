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

import { useCallback, useEffect, useMemo, useRef, useState, type FC } from 'react';
import { Alert, Box, Button, PageContent, PageTitle, Typography } from '@wso2/oxygen-ui';
import { ChoreoLoader } from './components/ChoreoLoader';
import DeployPage from './DeployPage';
import { createDeployClient, gatewayTypeForKind, takesEndpointUrl, type ArtifactKind } from './deployApi';
import {
  API_DEPLOY_CLICK,
  API_DEPLOY_OPEN,
  BUILD_DELETE_CLICK,
  DEPLOYMENT_UNDEPLOY_CLICK,
  featureArtifactKind,
  GATEWAY_REGISTER_CLICK,
  type DeployMode,
} from './featureUsage';
import { createManagedGatewaysClient } from './managedGatewaysApi';
import {
  createSelfHostedGatewaysClient,
  defaultSelfHostedName,
  latestVersionFor,
} from './selfHostedGatewaysApi';
import SelfHostedSetupDrawer from './components/SelfHostedSetupDrawer';
import { CONTROL_PLANE_HOST_PLACEHOLDER } from './components/GatewaySetupSteps';
import { isSettling } from './utils/status';
import type { CloudHostPort, GatewayVersionEntry } from './hostPort';
import {
  API_DEPLOYMENT_OPERATIONS,
  ARTIFACT_READ_OPERATIONS,
  GATEWAY_CREATE_OPERATIONS,
  permissionsOf,
} from './permissions';
import type { ApiOwnership, Build, Environment } from './types';

export type DeployFeatureProps = {
  port: CloudHostPort;
  /**
   * The artifact kind being deployed. Defaults to REST APIs, which is what the
   * console's API Deploy page shows.
   */
  kind?: ArtifactKind;
  /**
   * The artifact's handle, for hosts whose Port does not carry one — the AI
   * Workspace reads it off the route and passes it in. Falls back to the Port's
   * `apiHandle`.
   */
  artifactHandle?: string;
};

/** How often to re-read while a deployment is still settling. */
const POLL_INTERVAL_MS = 4000;

/** How long a managed gateway may stay in provisioning before the page stops waiting for it. */
const PROVISIONING_TIMEOUT_MS = 10 * 60 * 1000;

const errorMessage = (error: unknown, fallback: string) =>
  error instanceof Error ? error.message : fallback;

/**
 * The extension's `render(port)` result: the API's deployment pipeline, backed by
 * the platform API through the host-injected `apiFetch`.
 *
 * This component owns all data and actions; `DeployPage` only lays the stages
 * out. The server owns the rules — which environments exist, in what order, which
 * gateways they have, and whether a promotion is allowed — so this never
 * assembles a pipeline itself and cannot offer a deployment the server would
 * reject.
 */
const DeployFeature: FC<DeployFeatureProps> = ({ port, kind = 'RestApi', artifactHandle }) => {
  const {
    apiFetch,
    projectHandle,
    apiHandle,
    notify,
    gatewayVersions,
    gatewayControlPlaneHost,
    trackFeature,
    resources,
    moesifAnalytics,
  } = port;
  const artifactKind = featureArtifactKind(kind);
  const permissions = permissionsOf(port);
  const handle = artifactHandle ?? apiHandle;

  // What the signed-in user may be offered, from the scopes each operation
  // accepts. The server still decides; this keeps the page from offering a call
  // it would refuse, and from making one it knows will be refused.
  const canView =
    permissions.canAny(API_DEPLOYMENT_OPERATIONS.ListApiDeployments) &&
    permissions.canAny(API_DEPLOYMENT_OPERATIONS.ListApiBuilds);
  const canDeploy = permissions.canAny(API_DEPLOYMENT_OPERATIONS.DeployApi);
  const canUndeploy = permissions.canAny(API_DEPLOYMENT_OPERATIONS.UndeployApi);
  const canDeleteBuild = permissions.canAny(API_DEPLOYMENT_OPERATIONS.DeleteApiBuild);
  const canAddGateway = permissions.canAny(GATEWAY_CREATE_OPERATIONS);
  // The gateway type this artifact kind deploys to: AI artifacts need AI gateways.
  const gatewayType = gatewayTypeForKind(kind);
  // Identifies the artifact this page is showing. A create that was started for another
  // one must not leak its result into this one.
  const scopeKey = `${projectHandle ?? ''}/${handle ?? ''}/${kind}`;
  const scopeRef = useRef(scopeKey);
  scopeRef.current = scopeKey;

  const [environments, setEnvironments] = useState<Environment[]>([]);
  const [builds, setBuilds] = useState<Build[]>([]);
  const [apiName, setApiName] = useState<string | undefined>(undefined);
  const [apiEndpointUrl, setApiEndpointUrl] = useState<string | undefined>(undefined);
  // Starts unresolved: deploy actions stay disabled until a successful read
  // confirms the control plane owns this API.
  const [ownership, setOwnership] = useState<ApiOwnership>('checking');
  // Whether this kind's deployments carry a backend URL at all. A REST API's does;
  // an MCP server's and an LLM proxy's upstream belongs to the artifact, so the form
  // neither asks for one nor sends one.
  const takesEndpoint = takesEndpointUrl(kind);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  // The managed gateway being created from the empty page, until it is active.
  const [provisioning, setProvisioning] = useState<{
    startedAt: number;
    environment: string;
    gatewayId?: string;
  } | null>(null);
  // The self-hosted gateway just added, whose setup steps the drawer shows. It lives
  // here rather than on the empty page, which gives way to the pipeline once the
  // gateway exists.
  const [selfHosted, setSelfHosted] = useState<{
    id: string;
    environment: string;
    token: string | null;
    version?: GatewayVersionEntry;
  } | null>(null);
  // Set from the moment the self-hosted registration request is sent until it
  // resolves (success or failure) — covers the brief window before `selfHosted`
  // exists, during which the empty page's card shows a provisioning state like
  // the managed gateway's does.
  const [selfHostedPending, setSelfHostedPending] = useState<{ startedAt: number } | null>(null);
  const selfHostedClient = useMemo(() => createSelfHostedGatewaysClient(apiFetch), [apiFetch]);
  const gatewaysClient = useMemo(() => createManagedGatewaysClient(apiFetch), [apiFetch]);

  // Moving to another artifact drops whatever gateway creation was in flight for the last.
  useEffect(() => {
    setProvisioning(null);
    setSelfHosted(null);
    setSelfHostedPending(null);
  }, [scopeKey]);

  const client = useMemo(
    () =>
      projectHandle && handle
        ? createDeployClient(apiFetch, projectHandle, handle, kind)
        : null,
    [apiFetch, projectHandle, handle, kind]
  );

  // Kept in a ref so the poll can read the latest state without restarting on
  // every refresh.
  const settlingRef = useRef(false);
  settlingRef.current = isSettling(environments);

  // Numbers each load, so only the newest may write state: a load restarts when
  // `canView` changes on the same artifact, and `apiFetch` cannot be cancelled,
  // so an earlier read resolving last would otherwise put back what it saw.
  const loadSeqRef = useRef(0);

  const load = useCallback(
    async (options: { quiet?: boolean } = {}) => {
      const seq = ++loadSeqRef.current;
      if (!client || !canView) {
        // Also ends the spinner of a superseded foreground read, which no longer
        // clears it itself.
        setLoading(false);
        return;
      }
      // `DeployFeature` stays mounted when the route moves to another artifact, so a read
      // that was started for the last one can resolve after the next is showing. It must
      // not write its pipeline, builds or error over the new artifact's, nor may any
      // read that a newer one has superseded.
      const scope = scopeRef.current;
      const isStale = () => scopeRef.current !== scope || seq !== loadSeqRef.current;
      if (!options.quiet) setLoading(true);
      try {
        // The two reads are independent: the environments (and the gateways in them) are
        // what the setup drawer and the poll depend on, so they are kept even when the
        // builds read fails. The failure itself is still reported below.
        const [stages, prepared] = await Promise.allSettled([client.listEnvironments(), client.listBuilds()]);
        if (isStale()) return;
        if (stages.status === 'rejected') throw stages.reason;
        setEnvironments(stages.value);
        if (prepared.status === 'rejected') throw prepared.reason;
        setBuilds(prepared.value);
        setError(null);
      } catch (loadError) {
        if (isStale()) return;
        setError(errorMessage(loadError, 'Unable to load the deployment pipeline.'));
      } finally {
        // The newest read clears the spinner even when it is quiet: a foreground
        // read it superseded set it and, being stale, no longer clears it.
        if (!isStale()) setLoading(false);
      }
    },
    [canView, client]
  );

  useEffect(() => {
    void load();
  }, [load]);

  // The artifact's own record is read under its resource's scopes, not the
  // deployment ones, so a user holding only those cannot read it.
  const canReadArtifact = permissions.canAny(ARTIFACT_READ_OPERATIONS[kind]);

  // Read once per API rather than on every settling poll: neither the API's
  // backend URL nor its ownership is pipeline state. A failed read leaves the
  // pipeline viewable, but ownership unverified, so the actions stay disabled.
  // So does a read the user may not make: it is not attempted, and ownership
  // is left unverified rather than assumed — deploying an API a gateway owns
  // is what the check exists to prevent, and only the API's own record says
  // so. Only a REST API can be gateway-owned (see `readApi`), so for any other
  // kind the unreadable record changes nothing but the display name.
  useEffect(() => {
    if (!client || !canView) return undefined;
    if (!canReadArtifact) {
      setApiName(undefined);
      setApiEndpointUrl(undefined);
      setOwnership(kind === 'RestApi' ? 'unverified' : 'control-plane');
      return undefined;
    }
    let cancelled = false;
    setOwnership('checking');
    void client.readApi().then(
      (api) => {
        if (cancelled) return;
        setApiName(api.name);
        setApiEndpointUrl(api.endpointUrl);
        setOwnership(api.readOnly ? 'gateway' : 'control-plane');
      },
      () => {
        if (cancelled) return;
        setApiName(undefined);
        setApiEndpointUrl(undefined);
        setOwnership('unverified');
      }
    );
    return () => {
      cancelled = true;
    };
  }, [canReadArtifact, canView, client, kind]);

  // A deployment settles asynchronously once its gateway acknowledges, so poll
  // while anything is in flight and stop as soon as everything has settled.
  useEffect(() => {
    if (!client) return undefined;
    const timer = setInterval(() => {
      if (settlingRef.current) void load({ quiet: true });
    }, POLL_INTERVAL_MS);
    return () => clearInterval(timer);
  }, [client, load]);

  const runAction = useCallback(
    async (action: () => Promise<void>, success: string, failure: string) => {
      if (!client) return;
      setBusy(true);
      try {
        await action();
        // The host caches this API's gateways and deployments, and this call went around it.
        resources?.invalidate('apiDeployments');
        notify(success, 'success');
        await load({ quiet: true });
      } catch (actionError) {
        notify(errorMessage(actionError, failure), 'error');
      } finally {
        setBusy(false);
      }
    },
    [client, load, notify, resources]
  );

  /**
   * Deploy and promote are the same call: what separates them is whether a source
   * environment is named. Deploying to the first environment either ships a
   * selected build or creates a new one; promoting carries the source's build
   * forward.
   */
  const handleDeploy = (
    target: Environment,
    gateways: { gatewayId: string; endpointUrl?: string }[],
    from?: Environment,
    buildId?: string
  ) => {
    if (!client || gateways.length === 0) return;
    // A promotion is a deploy to the next environment, so it counts as one too;
    // `deploy_mode` tells the three apart. No build named means the server builds one.
    if (artifactKind) {
      const deployMode: DeployMode = from ? 'promote' : buildId ? 'deploy' : 'build-and-deploy';
      trackFeature?.(API_DEPLOY_CLICK, {
        artifact_kind: artifactKind,
        gateway_type: gatewayType,
        deploy_mode: deployMode,
      });
    }
    void runAction(
      () =>
        client.deploy({
          environment: target.name,
          gateways,
          fromEnvironment: from?.name,
          buildId,
        }),
      `${from ? 'Promoting to' : 'Deploying to'} ${target.name}.`,
      `Unable to ${from ? 'promote to' : 'deploy to'} ${target.name}.`
    );
  };

  /**
   * Deleting a build is how a slot is freed once the API is at its limit and
   * deploying is refused for it. The platform is the authority on whether a build
   * can go — a gateway may have claimed it since the page last loaded — so a
   * refusal surfaces as it comes back rather than being predicted here.
   */
  const handleDeleteBuild = (buildId: string) => {
    if (!client) return;
    if (artifactKind) trackFeature?.(BUILD_DELETE_CLICK, { artifact_kind: artifactKind });
    void runAction(
      () => client.deleteBuild(buildId),
      `Deleted build ${buildId}.`,
      `Unable to delete build ${buildId}.`
    );
  };

  const handleAddSelfHostedGateway = (environment: string) => {
    if (busy || provisioning || selfHostedPending || ownership !== 'control-plane') return;
    const scope = scopeRef.current;
    const version = latestVersionFor(gatewayVersions, gatewayType);
    trackFeature?.(GATEWAY_REGISTER_CLICK, { gateway_hosting: 'self-hosted', gateway_type: gatewayType });
    setBusy(true);
    setSelfHostedPending({ startedAt: Date.now() });
    selfHostedClient
      .createDefaultGateway(environment, version?.version, gatewayType)
      .then(
        ({ id, token }) => {
          if (scopeRef.current !== scope) return undefined;
          setSelfHosted({ id, environment, token, version });
          notify(`Self-hosted gateway "${defaultSelfHostedName(gatewayType)}" registered.`, 'success');
          // The gateway exists from here on. `load` reports its own failure through the page's
          // error state, and the setup drawer stays visible either way.
          return load({ quiet: true });
        },
        (createError) => {
          if (scopeRef.current === scope) notify(errorMessage(createError, 'Unable to register the gateway.'), 'error');
        }
      )
      .finally(() => {
        if (scopeRef.current !== scope) return;
        setBusy(false);
        setSelfHostedPending(null);
      });
  };

  const handleAddCloudGateway = (environment: string) => {
    if (busy || provisioning || selfHostedPending || ownership !== 'control-plane') return;
    const scope = scopeRef.current;
    trackFeature?.(GATEWAY_REGISTER_CLICK, { gateway_hosting: 'managed', gateway_type: gatewayType });
    setProvisioning({ startedAt: Date.now(), environment });
    gatewaysClient.createDefaultGateway(environment, gatewayType).then(
      ({ id }) => {
        if (scopeRef.current !== scope) return;
        setProvisioning((current) => (current ? { ...current, gatewayId: id } : current));
      },
      (createError) => {
        if (scopeRef.current !== scope) return;
        setProvisioning(null);
        notify(errorMessage(createError, 'Unable to create the gateway.'), 'error');
      }
    );
  };

  // Until the gateway is really active, keep reading the managed gateways. Once
  // it is, the pipeline is read again and now has a gateway to deploy to. The gateway
  // is followed by the id the create returned, never by name: another gateway in the
  // environment can carry the same one.
  useEffect(() => {
    if (!provisioning) return undefined;
    let cancelled = false;
    const timedOut = () => Date.now() - provisioning.startedAt > PROVISIONING_TIMEOUT_MS;
    // The gateway may exist even though the page gave up waiting, so read the pipeline again.
    const giveUp = () => {
      setProvisioning(null);
      notify('The gateway is taking longer than expected. Check the Gateways page for its status.', 'warning');
      void load({ quiet: true });
    };
    const check = async () => {
      try {
        const gateways = await gatewaysClient.listGateways(gatewayType);
        if (cancelled) return;
        const mine = provisioning.gatewayId
          ? gateways.find((gateway) => gateway.id === provisioning.gatewayId)
          : undefined;
        if (mine?.status === 'active') {
          setProvisioning(null);
          void load({ quiet: true });
        } else if (mine?.status === 'failed') {
          setProvisioning(null);
          notify(mine.statusReason || 'The gateway could not be created.', 'error');
        } else if (timedOut()) {
          giveUp();
        }
      } catch {
        // A failed read is retried on the next tick — but not for ever.
        if (!cancelled && timedOut()) giveUp();
      }
    };
    const timer = setInterval(() => void check(), POLL_INTERVAL_MS);
    return () => {
      cancelled = true;
      clearInterval(timer);
    };
  }, [provisioning, gatewaysClient, gatewayType, load, notify]);

  // The registered self-hosted gateway is up once the pipeline lists it as active.
  const selfHostedActive = selfHosted
    ? environments
        .flatMap((environment) => environment.gateways)
        .some((gateway) => gateway.id === selfHosted.id && gateway.health === 'active')
    : false;

  // While the setup drawer waits for the gateway to connect, nothing else is settling, so
  // the pipeline would stay as it was. Read it again until the gateway shows as active.
  const waitingForSelfHosted = selfHosted !== null && !selfHostedActive;
  useEffect(() => {
    if (!waitingForSelfHosted) return undefined;
    const timer = setInterval(() => void load({ quiet: true }), POLL_INTERVAL_MS);
    return () => clearInterval(timer);
  }, [waitingForSelfHosted, load]);

  const handleStop = (environment: Environment, gatewayId: string) => {
    const gateway = environment.gateways.find((candidate) => candidate.id === gatewayId);
    if (!client || !gateway?.deploymentId) return;
    if (artifactKind) trackFeature?.(DEPLOYMENT_UNDEPLOY_CLICK, { artifact_kind: artifactKind });
    void runAction(
      () => client.undeploy(environment.name, gatewayId, gateway.deploymentId!),
      `Stopping ${gateway.name}.`,
      `Unable to stop ${gateway.name}.`
    );
  };

  // Kept apart from the page below so it stays up when the pipeline cannot be read: the
  // token and the setup steps are the only way to connect the gateway just registered.
  const setupDrawer = selfHosted ? (
    <SelfHostedSetupDrawer
      key={selfHosted.id}
      open
      gatewayName={defaultSelfHostedName(gatewayType)}
      environment={selfHosted.environment}
      versionEntry={selfHosted.version}
      controlPlaneHost={gatewayControlPlaneHost ?? CONTROL_PLANE_HOST_PLACEHOLDER}
      initialToken={selfHosted.token}
      isActive={selfHostedActive}
      onHasActiveToken={() => selfHostedClient.hasActiveToken(selfHosted.id)}
      onGenerateToken={() => selfHostedClient.generateToken(selfHosted.id)}
      onReconfigureToken={() => selfHostedClient.reconfigureToken(selfHosted.id)}
      trackFeature={trackFeature}
      moesifAnalytics={moesifAnalytics}
      onError={(message) => notify(message, 'error')}
      onClose={() => setSelfHosted(null)}
    />
  ) : null;

  // `handle`, not the Port's apiHandle: the AI Workspace passes the artifact in
  // rather than carrying it on the Port, and this guard is what decides whether the
  // page can load at all.
  if (!projectHandle || !handle) {
    return (
      <PageContent fullWidth sx={{ minWidth: 0 }}>
        <PageTitle sx={{ mb: 2 }}>
          <PageTitle.Header>Deploy</PageTitle.Header>
        </PageTitle>
        <Typography variant="body2" color="text.secondary">
          Open an API within a project to deploy it.
        </Typography>
      </PageContent>
    );
  }

  if (!canView) {
    return (
      <PageContent fullWidth sx={{ minWidth: 0 }}>
        <PageTitle sx={{ mb: 2 }}>
          <PageTitle.Header>Deploy</PageTitle.Header>
        </PageTitle>
        <Alert severity="warning">You don&apos;t have permission to view deployments.</Alert>
      </PageContent>
    );
  }

  if (loading) {
    return (
      <PageContent fullWidth sx={{ minWidth: 0 }}>
        <PageTitle sx={{ mb: 2 }}>
          <PageTitle.Header>Deploy</PageTitle.Header>
        </PageTitle>
        <ChoreoLoader />
      </PageContent>
    );
  }

  if (error) {
    return (
      <PageContent fullWidth sx={{ minWidth: 0 }}>
        <PageTitle sx={{ mb: 2 }}>
          <PageTitle.Header>Deploy</PageTitle.Header>
        </PageTitle>
        <Box
          sx={{
            border: '1px dashed',
            borderColor: 'divider',
            borderRadius: 1.5,
            py: 6,
            px: 3,
            textAlign: 'center',
          }}
        >
          <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
            {error}
          </Typography>
          <Button variant="outlined" size="small" onClick={() => void load()}>
            Retry
          </Button>
        </Box>
        {setupDrawer}
      </PageContent>
    );
  }

  return (
    <>
    <DeployPage
      environments={environments}
      builds={builds}
      apiName={apiName ?? handle}
      apiEndpointUrl={apiEndpointUrl}
      onAddGateway={handleAddSelfHostedGateway}
      onAddCloudGateway={handleAddCloudGateway}
      provisioning={provisioning ?? undefined}
      selfHostedPending={selfHostedPending ?? undefined}
      takesEndpoint={takesEndpoint}
      ownership={ownership}
      canDeploy={canDeploy}
      canUndeploy={canUndeploy}
      canDeleteBuild={canDeleteBuild}
      canAddGateway={canAddGateway}
      busy={busy}
      onDeploy={handleDeploy}
      onStopGateway={handleStop}
      onDeleteBuild={handleDeleteBuild}
      onDialogOpen={(mode) => {
        if (artifactKind) trackFeature?.(API_DEPLOY_OPEN, { artifact_kind: artifactKind, deploy_mode: mode });
      }}
    />
    {setupDrawer}
    </>
  );
};

export default DeployFeature;
