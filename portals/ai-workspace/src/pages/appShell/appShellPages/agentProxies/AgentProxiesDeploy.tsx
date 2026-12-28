/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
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

import { useNavigate, useParams } from 'react-router-dom';
import {
  Alert,
  Button,
  CircularProgress,
  PageContent,
  Stack,
  Typography,
} from '@wso2/oxygen-ui';
import { ChevronLeft } from '@wso2/oxygen-ui-icons-react';
import { FormattedMessage } from 'react-intl';
import {
  GatewayDeployProvider,
  useGatewayDeploy,
} from '../../../../contexts/GatewayDeployContext';
import { GatewayDeployMainSection } from '../../../../Components/GatewayDeploy';
import {
  AgentProxyProvider,
  useAgentProxy,
} from '../../../../contexts/agentProxy';
import { AIEntityProvider } from '../../../../contexts/AIEntitiesContext';
import { GuardrailsProvider } from '../../../../contexts/GuardrailsContext';
import { POLICY_CATEGORIES } from '../../../../Components/GuardrailPill';
import type { AgentProxy } from '../../../../utils/types';
import ExternalServerStepBanner from '../quickStart/ExternalServerStepBanner';
import type { ExternalServerStepBannerStepId } from '../quickStart/ExternalServerStepBanner';
import { useOrgReadOnly } from '../../../../Components/common/ReadOnlyTooltip';

type AgentProxiesDeployLayoutProps = {
  agentProxy: AgentProxy | null;
};

function AgentProxiesDeployLayout({ agentProxy }: AgentProxiesDeployLayoutProps) {
  const navigate = useNavigate();
  const { deployments } = useGatewayDeploy();

  const hasDeployments = (deployments?.list ?? []).some((d) => d.status === 'DEPLOYED');
  const hasPolicies = Boolean(
    (agentProxy?.a2a?.operationConfigs?.policies?.length ?? 0) > 0 ||
      (agentProxy?.a2a?.operationConfigs?.operations ?? []).some(
        (operation) => (operation.policies?.length ?? 0) > 0
      )
  );
  // Whether the artifact itself was created from a gateway, which owns its
  // runtime configuration. Kept separate from the flag below because only this
  // one is true of the artifact: the gateway-managed banners and warnings speak
  // about the gateway, and must not appear merely because the organization has
  // gone read-only.
  const isGatewayManagedAgentProxy = Boolean(agentProxy?.readOnly);
  // Everything that only disables a control reads this one: an organization
  // that may not write at all disables the same controls the gateway does.
  const isReadOnly = useOrgReadOnly() || isGatewayManagedAgentProxy;

  const handleStepClick = (stepId: ExternalServerStepBannerStepId) => {
    if (stepId === 'add-policies') {
      navigate(-1);
    }
  };

  return (
    <PageContent fullWidth>
      <Button size="small" startIcon={<ChevronLeft size={24} />} onClick={() => navigate(-1)}>
        <FormattedMessage
          id="aiWorkspace.pages.appShell.appShellPages.agentProxies.deploy.back.to.agent.proxy"
          defaultMessage="Back to Agent Proxy"
        />
      </Button>

      <ExternalServerStepBanner
        serverName={agentProxy?.displayName}
        fallbackName="Agent Proxy"
        description="Connect an A2A agent, configure policies, then deploy it to a gateway."
        hasPolicies={hasPolicies}
        hasDeployments={hasDeployments}
        onStepClick={handleStepClick}
      />

      <Stack spacing={2} sx={{ mt: 2 }}>
        <Typography variant="h3">
          <FormattedMessage
            id="aiWorkspace.pages.appShell.appShellPages.agentProxies.deploy.deploy.to.gateway"
            defaultMessage="Deploy to Gateway"
          />
        </Typography>
        <Typography variant="subtitle2">
          <FormattedMessage
            id="aiWorkspace.pages.appShell.appShellPages.agentProxies.deploy.deploy.agent.proxy.to.your.gateways"
            defaultMessage="Deploy Agent Proxy to your Gateways"
          />
        </Typography>
        {isGatewayManagedAgentProxy && (
          <Alert severity="info">
            This Agent proxy was created from a gateway. You can view its
            deployments, but deploy, redeploy, restore and undeploy actions are
            managed by the gateway and are unavailable in AI Workspace.
          </Alert>
        )}
        <GatewayDeployMainSection showConfigureOption={false} />
      </Stack>
    </PageContent>
  );
}

function AgentProxiesDeployContent({
  agentProxyId,
}: {
  agentProxyId: string;
}) {
  const { agentProxy, isLoading: loading, error } = useAgentProxy();

  if (loading) {
    return (
      <PageContent fullWidth>
        <Stack alignItems="center" sx={{ py: 6 }}>
          <CircularProgress />
        </Stack>
      </PageContent>
    );
  }

  // A failed or empty fetch must NOT fall back to a writable deploy UI: the
  // read-only guard is derived from the Agent proxy, so rendering the deploy
  // actions without a resolved resource would expose deploy/undeploy on a
  // gateway-managed (read-only) proxy. Show an error instead and gate the
  // writable UI entirely.
  if (error || !agentProxy) {
    return (
      <PageContent fullWidth>
        <Alert severity="error">
          <FormattedMessage
            id="aiWorkspace.pages.appShell.appShellPages.agentProxies.deploy.failed.to.load.agent.proxy"
            defaultMessage="Failed to load the Agent proxy. Please try again."
          />
        </Alert>
      </PageContent>
    );
  }

  return (
    <AIEntityProvider type="agent-proxy" id={agentProxyId} initialEntity={agentProxy}>
      {/* Agent policies can come from any category, so all are loaded for the version check. */}
      <GuardrailsProvider categories={POLICY_CATEGORIES.join(',')}>
        <GatewayDeployProvider
          apiId={agentProxyId}
          resourceType="agent-proxy"
          readOnly={Boolean(agentProxy.readOnly)}
        >
          <AgentProxiesDeployLayout agentProxy={agentProxy} />
        </GatewayDeployProvider>
      </GuardrailsProvider>
    </AIEntityProvider>
  );
}

export default function AgentProxiesDeploy() {
  const { agentProxyId } = useParams<{ agentProxyId: string }>();

  if (!agentProxyId) {
    return (
      <PageContent fullWidth>
        <Typography variant="h6">
          <FormattedMessage
            id="aiWorkspace.pages.appShell.appShellPages.agentProxies.deploy.agent.proxy.id.is.required"
            defaultMessage="Agent proxy ID is required"
          />
        </Typography>
      </PageContent>
    );
  }

  return (
    <AgentProxyProvider agentProxyId={agentProxyId}>
      <AgentProxiesDeployContent agentProxyId={agentProxyId} />
    </AgentProxyProvider>
  );
}
