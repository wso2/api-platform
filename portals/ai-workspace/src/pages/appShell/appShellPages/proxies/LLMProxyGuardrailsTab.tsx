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

import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  Box,
  Button,
  Card,
  CardContent,
  Chip,
  CircularProgress,
  Collapse,
  Divider,
  Drawer,
  Grid,
  IconButton,
  InputAdornment,
  ListItemButton,
  Stack,
  TextField,
  Tooltip,
  Typography,
} from '@wso2/oxygen-ui';
import {
  Plus,
  ArrowUpDown,
  ChevronDown,
  ChevronUp,
  Search,
  ShieldCheck,
  X,
} from '@wso2/oxygen-ui-icons-react';
import YAML from 'yaml';
import { getGuardrails, getPolicies } from '../../../../apis/policyHubApis';
import { getGatewayCustomPolicies } from '../../../../apis/gatewayPolicyApis';
import type { GatewayCustomPolicy } from '../../../../apis/gatewayPolicyApis';
import { useProxy } from '../../../../contexts/proxy';
import { useGuardrails } from '../../../../contexts/GuardrailsContext';
import { logger } from '../../../../utils/logger';
import NoData from '../../../../assets/images/NoData.svg';
import {
  DraggableGuardrailPill,
  PoliciesReorderHelp,
  POLICY_CATEGORIES,
  PolicyCategorySelector,
  reorderItem,
  reorderItemsWithinIndexes,
} from '../../../../Components/GuardrailPill';
import { ResourceRow } from '../../../../Components/ResourceView';
import PolicyParameterEditor from '../../PolicyParameterEditor/PolicyParameterEditor';
import type {
  ParameterSchema,
  PolicyDefinition,
  ParameterValues,
} from '../../PolicyParameterEditor/types';
import type { PolicyHubPolicy } from '../../../../utils/types';
import { toMajorVersionLabel } from '../../../../utils/policyCompatibility';
import { parsePolicyYaml } from '../../PolicyParameterEditor/yamlParser';
import { FormattedMessage } from 'react-intl';
import ErrorAlert from '../../../../Components/common/ErrorAlert';
import PartialLoadWarning from '../../../../Components/common/PartialLoadWarning';
import { DisabledActionTooltip } from '../../../../utils/readOnlyArtifacts';
import { useAppAuth } from '../../../../contexts/AppAuthContext';
import { NO_PERMISSION_TOOLTIP, SCOPES } from '../../../../auth/permissions';
import { useOrgReadOnly } from '../../../../Components/common/ReadOnlyTooltip';
import SecretReferenceNote from '../../../../Components/common/SecretReferenceNote';

// ─── Shared helpers ──────────────────────────────────────────────────────────

type ResourceItem = {
  method: string;
  path: string;
  summary?: string;
  tags?: string[];
};

type DrawerContext =
  | { scope: 'global' }
  | { scope: 'resource'; method: string; path: string };

const matchesResource = (
  pathConfig: { path: string; methods: string[] },
  resource: ResourceItem
) => {
  if (!pathConfig || !resource) return false;
  if (pathConfig.path !== resource.path) return false;
  return (pathConfig.methods || [])
    .map((m) => m.toUpperCase())
    .includes(resource.method.toUpperCase());
};

function extractResourcesFromSpecJson(spec: any): ResourceItem[] {
  const paths = spec?.paths;
  if (!paths || typeof paths !== 'object') return [];
  const httpMethods = new Set([
    'get',
    'post',
    'put',
    'delete',
    'patch',
    'head',
    'options',
  ]);
  const extracted: ResourceItem[] = [];
  Object.keys(paths).forEach((path) => {
    const operations = paths[path];
    if (!operations || typeof operations !== 'object') return;
    Object.keys(operations).forEach((methodKey) => {
      if (!httpMethods.has(methodKey.toLowerCase())) return;
      const op = operations[methodKey] || {};
      extracted.push({
        method: methodKey.toUpperCase(),
        path,
        summary: op?.summary || op?.description || undefined,
        tags: Array.isArray(op?.tags) ? op.tags : undefined,
      });
    });
  });
  extracted.sort((a, b) => {
    const p = a.path.localeCompare(b.path);
    return p !== 0 ? p : a.method.localeCompare(b.method);
  });
  return extracted;
}

const parseOpenApiText = (text: string): ResourceItem[] => {
  if (!text.trim()) return [];
  try {
    return extractResourcesFromSpecJson(JSON.parse(text));
  } catch {
    /* fall through */
  }
  try {
    return extractResourcesFromSpecJson(YAML.parse(text));
  } catch (err) {
    logger.error('Failed to parse OpenAPI spec:', err);
    return [];
  }
};

/** A drawer list entry — either a Policy Hub guardrail or a synced gateway
 * custom policy, rendered and clicked through the same UI. */
type DrawerGuardrailItem = PolicyHubPolicy & {
  isCustomPolicy?: boolean;
  customPolicyUuid?: string;
  customPolicyDefinition?: Record<string, unknown>;
};

/** Custom policy versions come back as full semver with a "v" prefix (e.g.
 * "v1.0.0"), unlike Policy Hub guardrails which are already display-formatted
 * (e.g. "1.0"). Reformat to major.minor so both render the same way. */
const formatPolicyVersion = (version?: string): string => {
  if (!version) return '0';
  const [major = '0', minor = '0'] = version.replace(/^v/i, '').split('.');
  return `${major}.${minor}`;
};

const toDrawerItem = (policy: GatewayCustomPolicy): DrawerGuardrailItem => ({
  name: policy.name,
  version: formatPolicyVersion(policy.version),
  displayName: policy.displayName || policy.name,
  description: policy.description,
  provider: policy.provider,
  isCustomPolicy: true,
  customPolicyUuid: policy.uuid,
  customPolicyDefinition: policy.policyDefinition,
});

/** Custom policies already carry their full definition inline (no policy-hub
 * YAML fetch needed) — just reshape it into a PolicyDefinition. */
const buildPolicyDefinitionFromCustomPolicy = (item: {
  name: string;
  version: string;
  description?: string;
  policyDefinition?: Record<string, unknown>;
}): PolicyDefinition => {
  const def = (item.policyDefinition ?? {}) as {
    description?: string;
    parameters?: ParameterSchema;
    systemParameters?: ParameterSchema;
  };
  return {
    name: item.name,
    version: item.version,
    description: item.description || def.description || '',
    parameters: def.parameters ?? { type: 'object', properties: {} },
    systemParameters: def.systemParameters,
  };
};

// ─── Component ───────────────────────────────────────────────────────────────

/**
 * Guardrails tab — mirrors `ServiceProviderGuardrailsTab` but operates on
 * `proxy.policies`.
 */
export default function LLMProxyGuardrailsTab() {
  const { proxy, setLocalProxy } = useProxy();
  // An action is locked either because the artifact is gateway-managed or
  // because the caller lacks the update scope; both disable the same controls.
  const { hasPermission } = useAppAuth();
  const canEditProxy = hasPermission(SCOPES.LLM_PROXY_UPDATE);
  // Folded in with this artifact's own read-only flag: a read-only organization
  // may not write at all, so every control these gate is disabled for that
  // reason too, and no call site has to ask about both.
  const isReadOnlyProxy = useOrgReadOnly() || Boolean(proxy?.readOnly) || !canEditProxy;
  const lockedActionTooltip = canEditProxy ? undefined : NO_PERMISSION_TOOLTIP;
  const {
    guardrails: availableGuardrails = [],
    refreshGuardrails,
    getGuardrailDefinition,
  } = useGuardrails();

  const [openKey, setOpenKey] = useState<string | null>(null);
  const [resourceSearchQuery, setResourceSearchQuery] = useState('');
  const [sortByPolicy, setSortByPolicy] = useState(false);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [drawerContext, setDrawerContext] = useState<DrawerContext>({
    scope: 'global',
  });
  const [selectedGuardrail, setSelectedGuardrail] = useState<string | null>(
    null
  );
  const [isDetailView, setIsDetailView] = useState(false);
  const [policyDefinition, setPolicyDefinition] =
    useState<PolicyDefinition | null>(null);
  const [guardrailSettings, setGuardrailSettings] = useState<ParameterValues>(
    {}
  );
  const [definitionLoading, setDefinitionLoading] = useState(false);
  const [definitionError, setDefinitionError] = useState<string | null>(null);
  const [guardrailSearchQuery, setGuardrailSearchQuery] = useState('');
  const [editingTarget, setEditingTarget] = useState<{
    policyIndex: number;
    pathIndex: number | null;
    source: 'global' | 'operation' | 'legacy';
  } | null>(null);
  const [selectedCategories, setSelectedCategories] = useState<string[]>(['AI']);
  const [drawerGuardrails, setDrawerGuardrails] = useState<typeof availableGuardrails>([]);
  const [drawerGuardrailsLoading, setDrawerGuardrailsLoading] = useState(false);
  const [drawerGuardrailsError, setDrawerGuardrailsError] = useState<Error | null>(null);
  const [customPolicies, setCustomPolicies] = useState<GatewayCustomPolicy[]>([]);
  const [customPoliciesLoading, setCustomPoliciesLoading] = useState(false);
  const [customPoliciesError, setCustomPoliciesError] = useState<Error | null>(null);
  const [draggedGlobalPolicyIndex, setDraggedGlobalPolicyIndex] = useState<
    number | null
  >(null);
  const [dragOverGlobalPolicyIndex, setDragOverGlobalPolicyIndex] = useState<
    number | null
  >(null);
  const [draggedResourcePolicy, setDraggedResourcePolicy] = useState<{
    resourceKey: string;
    policyIndex: number;
  } | null>(null);
  const [dragOverResourcePolicy, setDragOverResourcePolicy] = useState<{
    resourceKey: string;
    policyIndex: number;
  } | null>(null);

  // The drawer list is assembled from two independent sources. Each records its
  // own failure so one being down still shows the other's policies, with a
  // retry for just the failed source.
  const fetchDrawerGuardrails = useCallback(async (categories: string[]) => {
    setDrawerGuardrailsLoading(true);
    setDrawerGuardrailsError(null);
    try {
      const showAll =
        categories.length === 0 ||
        categories.length === POLICY_CATEGORIES.length;
      const response = showAll
        ? await getPolicies()
        : await getGuardrails(categories.join(','));
      setDrawerGuardrails(response.data);
    } catch (e) {
      logger.error('Failed to load Policy Hub guardrails:', e);
      setDrawerGuardrails([]);
      setDrawerGuardrailsError(
        e instanceof Error ? e : new Error('Failed to load guardrails')
      );
    } finally {
      setDrawerGuardrailsLoading(false);
    }
  }, []);

  const fetchCustomPolicies = useCallback(async () => {
    setCustomPoliciesLoading(true);
    setCustomPoliciesError(null);
    try {
      const response = await getGatewayCustomPolicies();
      setCustomPolicies(response.list || []);
    } catch (e) {
      logger.error('Failed to load custom policies:', e);
      setCustomPolicies([]);
      setCustomPoliciesError(
        e instanceof Error ? e : new Error('Failed to load custom policies')
      );
    } finally {
      setCustomPoliciesLoading(false);
    }
  }, []);

  useEffect(() => {
    void fetchDrawerGuardrails(selectedCategories);
  }, [selectedCategories, fetchDrawerGuardrails]);

  useEffect(() => {
    void fetchCustomPolicies();
  }, [fetchCustomPolicies]);

  // Drawer list = Policy Hub guardrails for the selected categories, plus all
  // synced gateway custom policies (always shown, independent of category
  // filtering) — merged and sorted alphabetically by display name.
  const drawerItems: DrawerGuardrailItem[] = useMemo(() => {
    const customItems = customPolicies.map(toDrawerItem);
    return [...drawerGuardrails, ...customItems].sort((a, b) =>
      (a.displayName || a.name).localeCompare(b.displayName || b.name)
    );
  }, [drawerGuardrails, customPolicies]);

  const drawerItemsLoading = drawerGuardrailsLoading || customPoliciesLoading;

  // Custom policies applied to the proxy are indistinguishable from hub
  // policies once saved, so pill-edit needs its own name-keyed lookup.
  const customPolicyByName = useMemo(() => {
    const map = new Map<string, GatewayCustomPolicy>();
    customPolicies.forEach((p) => map.set(p.name, p));
    return map;
  }, [customPolicies]);

  // Reset drawer state on close
  useEffect(() => {
    if (!drawerOpen) {
      setIsDetailView(false);
      setPolicyDefinition(null);
      setGuardrailSettings({});
      setDefinitionError(null);
      setDefinitionLoading(false);
      setEditingTarget(null);
    }
  }, [drawerOpen]);

  const policies = proxy?.policies ?? [];

  // Create display name map from available guardrails
  const displayNameMap = useMemo(() => {
    const map: Record<string, string> = {};
    availableGuardrails.forEach((guardrail) => {
      if (guardrail.displayName) {
        map[guardrail.name] = guardrail.displayName;
      }
    });
    return map;
  }, [availableGuardrails]);

  // Helper to get display name with fallback chain
  const getDisplayName = (policyName: string): string =>
    displayNameMap[policyName] || policyName;

  const globalGuardrails = useMemo(() => {
    const items: Array<{
      id: string;
      name: string;
      displayName: string;
      version: string;
      source: 'global' | 'legacy';
      policyIndex: number;
      pathIndex: number | null;
    }> = [];

    // New globalPolicies list
    (proxy?.globalPolicies ?? []).forEach((policy, policyIndex) => {
      const version = policy.version
        ? `v${policy.version.replace(/^v/, '').split('.')[0]}`
        : 'v0';
      items.push({
        id: `global-${policy.name}-${version}-${policyIndex}`,
        name: policy.name,
        displayName: getDisplayName(policy.name),
        version,
        source: 'global',
        policyIndex,
        pathIndex: null,
      });
    });

    // Legacy policies with path === '/*'
    policies.forEach((policy, policyIndex) => {
      const version = policy.version
        ? `v${policy.version.split('.')[0]}`
        : 'v0';
      const displayName = getDisplayName(policy.name);
      if (!policy.paths || policy.paths.length === 0) {
        items.push({
          id: `legacy-${policy.name}-${version}-${policyIndex}-default`,
          name: policy.name,
          displayName,
          version,
          source: 'legacy',
          policyIndex,
          pathIndex: null,
        });
      } else {
        policy.paths.forEach((pathConfig, pathIndex) => {
          if (pathConfig.path === '/*') {
            items.push({
              id: `legacy-${policy.name}-${version}-${policyIndex}-${pathIndex}`,
              name: policy.name,
              displayName,
              version,
              source: 'legacy',
              policyIndex,
              pathIndex,
            });
          }
        });
      }
    });

    return items;
  }, [proxy?.globalPolicies, policies, displayNameMap]);

  const resources = useMemo(() => {
    const specResources = parseOpenApiText(proxy?.openapi || '');
    // A gateway-pushed proxy has no OpenAPI spec, so specResources is empty.
    // Derive a resource row for every concrete (method, path) referenced by an
    // operation/legacy policy so its guardrails are still shown and viewable in
    // the resource-wise section. Wildcard method ('*') / path ('/*') entries are
    // provider-wide (handled elsewhere) and are skipped here.
    const seen = new Set(
      specResources.map((r) => `${r.method.toUpperCase()} ${r.path}`)
    );
    const derived: ResourceItem[] = [];
    const addPaths = (
      paths?: Array<{ methods?: string[]; path: string }>
    ) => {
      (paths ?? []).forEach((pc) => {
        if (!pc?.path || pc.path === '/*') return;
        (pc.methods ?? []).forEach((m) => {
          const method = (m || '').toUpperCase();
          if (!method || method === '*') return;
          const dedupeKey = `${method} ${pc.path}`;
          if (seen.has(dedupeKey)) return;
          seen.add(dedupeKey);
          derived.push({ method, path: pc.path });
        });
      });
    };
    (proxy?.operationPolicies ?? []).forEach((p) => addPaths(p.paths));
    policies.forEach((p) => addPaths(p.paths));
    return [...specResources, ...derived];
  }, [proxy?.openapi, proxy?.operationPolicies, policies]);

  const selectedGuardrailPolicy =
    drawerItems.find((p) => p.name === selectedGuardrail) ??
    availableGuardrails.find((p) => p.name === selectedGuardrail);
  const selectedGuardrailVersion = selectedGuardrailPolicy?.version
    ? `v${selectedGuardrailPolicy.version.replace(/^v/i, '').split('.')[0]}`
    : 'v0';

  // ── Drawer openers ──────────────────────────────────────────────────────

  const openAddDrawerForGlobal = () => {
    if (isReadOnlyProxy) return;
    setEditingTarget(null);
    setDrawerContext({ scope: 'global' });
    setDrawerOpen(true);
  };

  const openAddDrawerForResource = (method: string, path: string) => {
    if (isReadOnlyProxy) return;
    setEditingTarget(null);
    setDrawerContext({ scope: 'resource', method, path });
    setDrawerOpen(true);
  };

  const handleEditGuardrailPill = (
    policyIndex: number,
    pathIndex: number | null,
    scope: DrawerContext,
    source: 'global' | 'operation' | 'legacy'
  ) => {
    let policyName: string;
    let policyVersion: string | undefined;
    let existingParams: ParameterValues = {};

    if (source === 'global') {
      const policy = (proxy?.globalPolicies ?? [])[policyIndex];
      if (!policy) return;
      policyName = policy.name;
      policyVersion = policy.version;
      existingParams = (policy.params as ParameterValues) ?? {};
    } else if (source === 'operation') {
      const policy = (proxy?.operationPolicies ?? [])[policyIndex];
      if (!policy) return;
      policyName = policy.name;
      policyVersion = policy.version;
      existingParams =
        pathIndex !== null
          ? ((policy.paths[pathIndex]?.params as ParameterValues) ?? {})
          : {};
    } else {
      const policy = policies[policyIndex];
      if (!policy) return;
      policyName = policy.name;
      policyVersion = policy.version;
      existingParams =
        pathIndex !== null
          ? ((policy.paths?.[pathIndex]?.params as ParameterValues) ?? {})
          : {};
    }

    setEditingTarget({ policyIndex, pathIndex, source });
    setDrawerContext(scope);
    setSelectedGuardrail(policyName);
    setGuardrailSettings(existingParams);
    setIsDetailView(true);
    setPolicyDefinition(null);
    setDefinitionError(null);
    setDrawerOpen(true);

    // Custom policies carry their definition inline — no policy-hub lookup.
    const customPolicy = customPolicyByName.get(policyName);
    if (customPolicy) {
      setPolicyDefinition(buildPolicyDefinitionFromCustomPolicy(customPolicy));
      return;
    }

    // Prefer the policy-hub version, but fall back to the applied policy's own
    // version so non-guardrail policies shown as pills (e.g. rate-limit policies,
    // which the guardrails hub list doesn't include) can still load their
    // definition. getGuardrailDefinition hits the generic policy-definition
    // endpoint, so it resolves any policy by name+version.
    const guardrailMeta = availableGuardrails.find(
      (g) => g.name === policyName
    );
    const definitionVersion = guardrailMeta?.version ?? policyVersion;
    if (!definitionVersion) {
      setDefinitionError('No version available for this policy.');
      return;
    }

    setDefinitionLoading(true);
    getGuardrailDefinition(policyName, definitionVersion)
      .then((response) => {
        const parsedDefinition = parsePolicyYaml(response);
        setPolicyDefinition(parsedDefinition);
      })
      .catch((e) => {
        logger.error('Failed to load guardrail definition:', e);
        setDefinitionError('Failed to load guardrail definition.');
      })
      .finally(() => {
        setDefinitionLoading(false);
      });
  };

  // ── Guardrail selection & definition loading ────────────────────────────

  const handleGuardrailClick = async (guardrail: DrawerGuardrailItem) => {
    if (isReadOnlyProxy) return;
    setSelectedGuardrail(guardrail.name);
    setIsDetailView(true);
    setPolicyDefinition(null);
    setGuardrailSettings({});
    setDefinitionError(null);

    if (guardrail.isCustomPolicy) {
      if (!guardrail.customPolicyDefinition) {
        setDefinitionError('No definition available for this custom policy.');
        return;
      }
      setPolicyDefinition(
        buildPolicyDefinitionFromCustomPolicy({
          name: guardrail.name,
          version: guardrail.version,
          description: guardrail.description,
          policyDefinition: guardrail.customPolicyDefinition,
        })
      );
      return;
    }

    if (!guardrail.version) {
      setDefinitionError('No version available for this guardrail.');
      return;
    }

    try {
      setDefinitionLoading(true);
      const response = await getGuardrailDefinition(
        guardrail.name,
        guardrail.version
      );
      setPolicyDefinition(parsePolicyYaml(response));
    } catch (e) {
      logger.error('Failed to load guardrail definition:', e);
      setDefinitionError('Failed to load guardrail definition.');
    } finally {
      setDefinitionLoading(false);
    }
  };

  const handleRetryDefinition = () => {
    if (!selectedGuardrailPolicy) return;

    void handleGuardrailClick(selectedGuardrailPolicy);
  };

  // ── Build path & submit ─────────────────────────────────────────────────

  const buildPolicyPath = (params: ParameterValues) => {
    if (drawerContext.scope === 'resource') {
      return {
        path: drawerContext.path,
        methods: [drawerContext.method],
        params,
      };
    }
    return { path: '/*', methods: ['*'], params };
  };

  const handlePolicySubmit = async (params: ParameterValues) => {
    if (isReadOnlyProxy || !proxy || !selectedGuardrailPolicy) return;

    if (editingTarget) {
      const { policyIndex, pathIndex, source } = editingTarget;
      if (source === 'global') {
        setLocalProxy((prev) => {
          if (!prev) return prev;
          const globalPolicies = [...(prev.globalPolicies ?? [])];
          globalPolicies[policyIndex] = { ...globalPolicies[policyIndex], params };
          return { ...prev, globalPolicies };
        });
      } else if (source === 'operation') {
        setLocalProxy((prev) => {
          if (!prev) return prev;
          const operationPolicies = [...(prev.operationPolicies ?? [])];
          const existing = operationPolicies[policyIndex];
          const paths = [...existing.paths];
          if (pathIndex !== null) {
            paths[pathIndex] = { ...paths[pathIndex], params };
          }
          operationPolicies[policyIndex] = { ...existing, paths };
          return { ...prev, operationPolicies };
        });
      } else {
        // legacy
        setLocalProxy((prev) => {
          if (!prev) return prev;
          const updated = [...(prev.policies ?? [])];
          const existing = updated[policyIndex];
          if (!existing) return prev;
          if (pathIndex !== null) {
            const existingPaths = [...(existing.paths ?? [])];
            existingPaths[pathIndex] = { ...existingPaths[pathIndex], params };
            updated[policyIndex] = { ...existing, paths: existingPaths };
          }
          return { ...prev, policies: updated };
        });
      }
    } else if (drawerContext.scope === 'global') {
      // Add mode — global scope → globalPolicies
      setLocalProxy((prev) => {
        if (!prev) return prev;
        const globalPolicies = [...(prev.globalPolicies ?? [])];
        globalPolicies.push({
          name: selectedGuardrailPolicy.name,
          version: selectedGuardrailVersion,
          params,
        });
        return { ...prev, globalPolicies };
      });
    } else {
      // Add mode — resource scope → operationPolicies
      const resourcePath = drawerContext.path;
      const resourceMethod = drawerContext.method;
      const newPathEntry = { path: resourcePath, methods: [resourceMethod], params };
      setLocalProxy((prev) => {
        if (!prev) return prev;
        const operationPolicies = [...(prev.operationPolicies ?? [])];
        const existingPolicyIndex = operationPolicies.findIndex(
          (p) =>
            p.name === selectedGuardrailPolicy.name &&
            p.version === selectedGuardrailVersion
        );
        if (existingPolicyIndex === -1) {
          operationPolicies.push({
            name: selectedGuardrailPolicy.name,
            version: selectedGuardrailVersion,
            paths: [newPathEntry],
          });
        } else {
          const existing = operationPolicies[existingPolicyIndex];
          operationPolicies[existingPolicyIndex] = {
            ...existing,
            paths: [...existing.paths, newPathEntry],
          };
        }
        return { ...prev, operationPolicies };
      });
    }

    setGuardrailSettings(params);
    setDrawerOpen(false);
    setIsDetailView(false);
  };

  const handleRemoveAppliedGuardrail = (
    policyIndex: number,
    pathIndex: number | null,
    source: 'global' | 'operation' | 'legacy'
  ) => {
    if (isReadOnlyProxy) return;
    if (source === 'global') {
      setLocalProxy((prev) => {
        if (!prev) return prev;
        return {
          ...prev,
          globalPolicies: (prev.globalPolicies ?? []).filter(
            (_, idx) => idx !== policyIndex
          ),
        };
      });
    } else if (source === 'operation') {
      setLocalProxy((prev) => {
        if (!prev) return prev;
        const operationPolicies = [...(prev.operationPolicies ?? [])];
        const existing = operationPolicies[policyIndex];
        if (pathIndex !== null) {
          const paths = existing.paths.filter((_, idx) => idx !== pathIndex);
          if (paths.length === 0) {
            operationPolicies.splice(policyIndex, 1);
          } else {
            operationPolicies[policyIndex] = { ...existing, paths };
          }
        } else {
          operationPolicies.splice(policyIndex, 1);
        }
        return { ...prev, operationPolicies };
      });
    } else {
      // legacy
      setLocalProxy((prev) => {
        if (!prev) return prev;
        const existingPolicies = prev.policies ?? [];
        const updatedPolicies = existingPolicies.flatMap((policy, index) => {
          if (index !== policyIndex) return [policy];
          if (pathIndex === null) return [];
          const existingPaths = policy.paths ?? [];
          const nextPaths = existingPaths.filter((_, idx) => idx !== pathIndex);
          if (nextPaths.length === 0) return [];
          return [{ ...policy, paths: nextPaths }];
        });
        return { ...prev, policies: updatedPolicies };
      });
    }
  };

  const handleReorderGlobalPolicy = (
    targetIndex: number,
    sourceIndex = draggedGlobalPolicyIndex
  ) => {
    if (
      isReadOnlyProxy ||
      sourceIndex === null ||
      sourceIndex === targetIndex
    ) {
      setDraggedGlobalPolicyIndex(null);
      setDragOverGlobalPolicyIndex(null);
      return;
    }

    setLocalProxy((prev) => {
      if (!prev) return prev;
      const globalPolicies = reorderItem(
        prev.globalPolicies ?? [],
        sourceIndex,
        targetIndex
      );
      return globalPolicies ? { ...prev, globalPolicies } : prev;
    });
    setDraggedGlobalPolicyIndex(null);
    setDragOverGlobalPolicyIndex(null);
  };

  const handleReorderResourcePolicy = (
    resourceKey: string,
    targetIndex: number,
    visiblePolicyIndexes: number[],
    sourceIndex = draggedResourcePolicy?.policyIndex
  ) => {
    if (
      isReadOnlyProxy ||
      sourceIndex === undefined ||
      (draggedResourcePolicy !== null &&
        draggedResourcePolicy.resourceKey !== resourceKey) ||
      sourceIndex === targetIndex
    ) {
      setDraggedResourcePolicy(null);
      setDragOverResourcePolicy(null);
      return;
    }

    setLocalProxy((prev) => {
      if (!prev) return prev;
      const operationPolicies = reorderItemsWithinIndexes(
        prev.operationPolicies ?? [],
        visiblePolicyIndexes,
        sourceIndex,
        targetIndex
      );
      return operationPolicies ? { ...prev, operationPolicies } : prev;
    });
    setDraggedResourcePolicy(null);
    setDragOverResourcePolicy(null);
  };

  // ── Render ──────────────────────────────────────────────────────────────

  return (
    <>
      <Grid container spacing={3}>
        {/* Global guardrails */}
        <Grid size={{ xs: 12 }}>
          <Grid container spacing={2} sx={{ alignItems: 'center' }}>
            <Grid size={{ xs: 12, sm: 'grow' }}>
              <Stack direction="row" alignItems="center" spacing={0.5}>
                <Typography variant="h6" sx={{ fontWeight: 600 }}>
                  <FormattedMessage
                    id="aiWorkspace.pages.appShell.appShellPages.proxies.LLMProxyGuardrailsTab.apply.global.guardrails"
                    defaultMessage={'Global Guardrails & Policies'}
                  />
                </Typography>
                <PoliciesReorderHelp />
              </Stack>
              <Typography variant="body2" color="text.secondary">
                <FormattedMessage
                  id="aiWorkspace.pages.appShell.appShellPages.proxies.LLMProxyGuardrailsTab.applies.for.all.resources"
                  defaultMessage={
                    'Applies to all resources. Drag policies to change their execution order.'
                  }
                />
              </Typography>
            </Grid>

            <Grid size={{ xs: 12, sm: 'auto' }}>
              <DisabledActionTooltip disabled={isReadOnlyProxy} title={lockedActionTooltip}>
                <span>
                  <Button
                    size="small"
                    variant="outlined"
                    startIcon={<Plus size={16} />}
                    onClick={openAddDrawerForGlobal}
                    disabled={isReadOnlyProxy}
                    sx={{ whiteSpace: 'nowrap' }}
                  >
                    Add
                  </Button>
                </span>
              </DisabledActionTooltip>
            </Grid>
          </Grid>

          <Stack
            direction="row"
            useFlexGap
            sx={{
              mt: 1.5,
              flexWrap: 'wrap',
              columnGap: 1,
              rowGap: 1.25,
            }}
          >
            {globalGuardrails.map((g) => {
              const isReorderable = !isReadOnlyProxy && g.source === 'global';
              const isDragOver =
                isReorderable &&
                dragOverGlobalPolicyIndex === g.policyIndex &&
                draggedGlobalPolicyIndex !== g.policyIndex;

              return (
                <DraggableGuardrailPill
                  key={g.id}
                  id={g.id}
                  label={`${g.displayName} (${g.version.replace(/^v/, '')})`}
                  reorderable={isReorderable}
                  isDragging={
                    isReorderable &&
                    draggedGlobalPolicyIndex === g.policyIndex
                  }
                  isDragOver={isDragOver}
                  onDragStart={() =>
                    setDraggedGlobalPolicyIndex(g.policyIndex)
                  }
                  onDragEnd={() => {
                    setDraggedGlobalPolicyIndex(null);
                    setDragOverGlobalPolicyIndex(null);
                  }}
                  onDragOver={() =>
                    setDragOverGlobalPolicyIndex(g.policyIndex)
                  }
                  onDrop={() => handleReorderGlobalPolicy(g.policyIndex)}
                  onKeyboardMove={(direction) =>
                    handleReorderGlobalPolicy(
                      g.policyIndex + direction,
                      g.policyIndex
                    )
                  }
                  onClick={() =>
                    handleEditGuardrailPill(g.policyIndex, g.pathIndex, {
                      scope: 'global',
                    }, g.source)
                  }
                  onRemove={
                    isReadOnlyProxy
                      ? undefined
                      : () =>
                        handleRemoveAppliedGuardrail(
                          g.policyIndex,
                          g.pathIndex,
                          g.source
                        )
                  }
                />
              );
            })}
          </Stack>
        </Grid>

        <Grid size={{ xs: 12 }}>
          <Divider />
        </Grid>

        {/* Resource-wise guardrails */}
        <Grid size={{ xs: 12, md: 12, lg: 12 }}>
          <Typography variant="h6" sx={{ mb: 1.5, fontWeight: 600 }}>
            <FormattedMessage
              id="aiWorkspace.pages.appShell.appShellPages.proxies.LLMProxyGuardrailsTab.apply.guardrails.resource.wise"
              defaultMessage="Resource-wise Guardrails & Policies"
            />
          </Typography>

          {resources.length > 0 && (
            <Grid container spacing={1} sx={{ mb: 1.5, alignItems: 'center' }}>
              <Grid size={{ xs: 12, sm: 'grow' }}>
                <TextField
                  size="small"
                  fullWidth
                  placeholder="Search resources"
                  value={resourceSearchQuery}
                  onChange={(e) => setResourceSearchQuery(e.target.value)}
                  slotProps={{
                    input: {
                      startAdornment: (
                        <InputAdornment position="start">
                          <Search size={16} />
                        </InputAdornment>
                      ),
                    },
                  }}
                />
              </Grid>
              <Grid size={{ xs: 12, sm: 'auto' }}>
                <Tooltip
                  title={
                    sortByPolicy
                      ? 'Show default order'
                      : 'Show resources with guardrails first'
                  }
                  arrow
                >
                  <Button
                    size="small"
                    variant="outlined"
                    startIcon={<ArrowUpDown size={16} />}
                    onClick={() => setSortByPolicy((prev) => !prev)}
                    sx={{
                      whiteSpace: 'nowrap',
                      ...(sortByPolicy && {
                        borderColor: 'success.main',
                        color: 'success.main',
                        backgroundColor: 'rgba(46, 125, 50, 0.08)',
                      }),
                    }}
                  >
                    Policy applied
                  </Button>
                </Tooltip>
              </Grid>
            </Grid>
          )}

          {resources.length === 0 ? (
            <Stack alignItems="center" spacing={1} sx={{ py: 4 }}>
              <Box
                component="img"
                src={NoData}
                alt="No resources"
                sx={{ width: 70 }}
              />
              <Typography variant="body2" color="text.secondary">
                <FormattedMessage
                  id="aiWorkspace.pages.appShell.appShellPages.proxies.LLMProxyGuardrailsTab.no.resources.available.add.an.openapi.spec.in.resources.tab"
                  defaultMessage={'No resources available.'}
                />
              </Typography>
            </Stack>
          ) : (
            <Box
              sx={{
                maxHeight: 360,
                overflowY: 'auto',
                pr: 0.5,
                mt: 1,
              }}
            >
              <Stack spacing={1.25}>
                {(() => {
                  const hasResourcePolicy = (resource: ResourceItem) =>
                    (proxy?.operationPolicies ?? []).some((policy) =>
                      policy.paths.some((pc) => matchesResource(pc, resource))
                    ) ||
                    policies.some((policy) =>
                      (policy.paths ?? []).some(
                        (pc) =>
                          pc.path !== '/*' && matchesResource(pc, resource)
                      )
                    );

                  const filteredResources = resources
                    .filter((resource) => {
                      if (!resourceSearchQuery.trim()) return true;
                      const query = resourceSearchQuery.toLowerCase();
                      return (
                        resource.path.toLowerCase().includes(query) ||
                        resource.method.toLowerCase().includes(query) ||
                        (resource.summary &&
                          resource.summary.toLowerCase().includes(query))
                      );
                    })
                    .sort((a, b) => {
                      if (sortByPolicy) {
                        const aHas = hasResourcePolicy(a) ? 0 : 1;
                        const bHas = hasResourcePolicy(b) ? 0 : 1;
                        if (aHas !== bHas) return aHas - bHas;
                        const aIsTextGen = a.tags?.includes('text-generation') ? 0 : 1;
                        const bIsTextGen = b.tags?.includes('text-generation') ? 0 : 1;
                        return aIsTextGen - bIsTextGen;
                      }
                      const aIsTextGen = a.tags?.includes('text-generation') ? 0 : 1;
                      const bIsTextGen = b.tags?.includes('text-generation') ? 0 : 1;
                      return aIsTextGen - bIsTextGen;
                    });

                  if (filteredResources.length === 0) {
                    return (
                      <Stack alignItems="center" spacing={1} sx={{ py: 4 }}>
                        <Typography variant="body2" color="text.secondary">
                          <FormattedMessage
                            id="aiWorkspace.pages.appShell.appShellPages.proxies.LLMProxyGuardrailsTab.no.matching.resources"
                            defaultMessage="No resources match your search."
                          />
                        </Typography>
                      </Stack>
                    );
                  }
                  return filteredResources.map((resource) => {
                    const method = resource.method.toUpperCase();
                    const key = `${method}-${resource.path}`;
                    const isOpen = openKey === key;

                    const resourceGuardrails = (() => {
                      const items: Array<{
                        id: string;
                        name: string;
                        displayName: string;
                        version: string;
                        source: 'operation' | 'legacy';
                        policyIndex: number;
                        pathIndex: number;
                      }> = [];
                      // New operationPolicies
                      (proxy?.operationPolicies ?? []).forEach(
                        (policy, policyIndex) => {
                          policy.paths.forEach((pc, pathIndex) => {
                            if (!matchesResource(pc, resource)) return;
                            const version = policy.version
                              ? `v${policy.version.replace(/^v/, '').split('.')[0]}`
                              : 'v0';
                            items.push({
                              id: `op-${policy.name}-${version}-${policyIndex}-${pathIndex}`,
                              name: policy.name,
                              displayName: getDisplayName(policy.name),
                              version,
                              source: 'operation',
                              policyIndex,
                              pathIndex,
                            });
                          });
                        }
                      );
                      // Legacy policies
                      policies.forEach((policy, policyIndex) => {
                        (policy.paths ?? []).forEach((pc, pathIndex) => {
                          if (pc.path === '/*') return;
                          if (!matchesResource(pc, resource)) return;
                          const version = policy.version
                            ? `v${policy.version.split('.')[0]}`
                            : 'v0';
                          items.push({
                            id: `legacy-${policy.name}-${version}-${policyIndex}-${pathIndex}`,
                            name: policy.name,
                            displayName: getDisplayName(policy.name),
                            version,
                            source: 'legacy',
                            policyIndex,
                            pathIndex,
                          });
                        });
                      });
                      return items;
                    })();
                    const visibleOperationPolicyIndexes = resourceGuardrails
                      .filter((item) => item.source === 'operation')
                      .map((item) => item.policyIndex);

                    return (
                      <Box key={key}>
                        <ResourceRow
                          resource={{ ...resource, method }}
                          onClick={() => setOpenKey(isOpen ? null : key)}
                          enablePolicyMapping
                          policies={resourceGuardrails.map((g) => ({
                            id: g.id,
                            displayName: g.displayName,
                            version: g.version,
                          }))}
                          trailing={
                            <Box
                              sx={{
                                display: 'flex',
                                alignItems: 'center',
                                gap: 0.5,
                              }}
                            >
                              {resourceGuardrails.length > 0 && (
                                <Tooltip title="Guardrails applied" arrow>
                                  <Box
                                    component="span"
                                    sx={{
                                      display: 'inline-flex',
                                      color: 'success.main',
                                    }}
                                  >
                                    <ShieldCheck size={18} />
                                  </Box>
                                </Tooltip>
                              )}
                              <IconButton
                                size="small"
                                onClick={(e) => {
                                  e.stopPropagation();
                                  setOpenKey(isOpen ? null : key);
                                }}
                              >
                                {isOpen ? (
                                  <ChevronUp size={18} />
                                ) : (
                                  <ChevronDown size={18} />
                                )}
                              </IconButton>
                            </Box>
                          }
                        />

                        <Collapse in={isOpen} timeout="auto" unmountOnExit>
                          <Card sx={{ mt: 1 }}>
                            <CardContent>
                              <Grid
                                container
                                spacing={1}
                                sx={{ alignItems: 'center' }}
                              >
                                <Grid size={{ xs: 12, sm: 'grow' }}>
                                  <Typography variant="subtitle2">
                                    <FormattedMessage
                                      id="aiWorkspace.pages.appShell.appShellPages.proxies.LLMProxyGuardrailsTab.guardrails"
                                      defaultMessage={'Guardrails & Policies'}
                                    />
                                  </Typography>
                                </Grid>
                                <Grid size={{ xs: 12, sm: 'auto' }}>
                                  <DisabledActionTooltip
                                    disabled={isReadOnlyProxy}
                                    title={lockedActionTooltip}
                                  >
                                    <span>
                                      <Button
                                        size="small"
                                        variant="outlined"
                                        startIcon={<Plus size={16} />}
                                        onClick={() =>
                                          openAddDrawerForResource(
                                            method,
                                            resource.path
                                          )
                                        }
                                        disabled={isReadOnlyProxy}
                                      >
                                        Add Guardrail
                                      </Button>
                                    </span>
                                  </DisabledActionTooltip>
                                </Grid>
                                <Grid size={{ xs: 12 }}>
                                  <Stack
                                    direction="row"
                                    spacing={1}
                                    useFlexGap
                                    sx={{ flexWrap: 'wrap' }}
                                  >
                                    {resourceGuardrails.length > 0 ? (
                                      resourceGuardrails.map((g) => {
                                        const isReorderable =
                                          !isReadOnlyProxy &&
                                          g.source === 'operation';
                                        const isDragging =
                                          isReorderable &&
                                          draggedResourcePolicy?.resourceKey ===
                                            key &&
                                          draggedResourcePolicy.policyIndex ===
                                            g.policyIndex;
                                        const isDragOver =
                                          isReorderable &&
                                          dragOverResourcePolicy?.resourceKey ===
                                            key &&
                                          dragOverResourcePolicy.policyIndex ===
                                            g.policyIndex &&
                                          !isDragging;

                                        return (
                                          <DraggableGuardrailPill
                                            key={g.id}
                                            id={g.id}
                                            label={`${
                                              g.displayName
                                            } (${g.version.replace(/^v/, '')})`}
                                            reorderable={isReorderable}
                                            isDragging={isDragging}
                                            isDragOver={isDragOver}
                                            onDragStart={() =>
                                              setDraggedResourcePolicy({
                                                resourceKey: key,
                                                policyIndex: g.policyIndex,
                                              })
                                            }
                                            onDragEnd={() => {
                                              setDraggedResourcePolicy(null);
                                              setDragOverResourcePolicy(null);
                                            }}
                                            onDragOver={() => {
                                              if (
                                                draggedResourcePolicy?.resourceKey ===
                                                key
                                              ) {
                                                setDragOverResourcePolicy({
                                                  resourceKey: key,
                                                  policyIndex: g.policyIndex,
                                                });
                                              }
                                            }}
                                            onDrop={() =>
                                              handleReorderResourcePolicy(
                                                key,
                                                g.policyIndex,
                                                visibleOperationPolicyIndexes
                                              )
                                            }
                                            onKeyboardMove={(direction) => {
                                              const position =
                                                visibleOperationPolicyIndexes.indexOf(
                                                  g.policyIndex
                                                );
                                              const targetIndex =
                                                visibleOperationPolicyIndexes[
                                                  position + direction
                                                ];
                                              if (targetIndex !== undefined) {
                                                handleReorderResourcePolicy(
                                                  key,
                                                  targetIndex,
                                                  visibleOperationPolicyIndexes,
                                                  g.policyIndex
                                                );
                                              }
                                            }}
                                            onClick={() =>
                                              handleEditGuardrailPill(
                                                g.policyIndex,
                                                g.pathIndex,
                                                {
                                                  scope: 'resource',
                                                  method,
                                                  path: resource.path,
                                                },
                                                g.source
                                              )
                                            }
                                            onRemove={
                                              isReadOnlyProxy
                                                ? undefined
                                                : () =>
                                                  handleRemoveAppliedGuardrail(
                                                    g.policyIndex,
                                                    g.pathIndex,
                                                    g.source
                                                  )
                                            }
                                          />
                                        );
                                      })
                                    ) : (
                                      <Typography
                                        variant="body2"
                                        color="text.secondary"
                                      >
                                        <FormattedMessage
                                          id="aiWorkspace.pages.appShell.appShellPages.proxies.LLMProxyGuardrailsTab.no.guardrails.added.yet"
                                          defaultMessage={
                                            'No added yet.'
                                          }
                                        />
                                      </Typography>
                                    )}
                                  </Stack>
                                </Grid>
                              </Grid>
                            </CardContent>
                          </Card>
                        </Collapse>
                      </Box>
                    );
                  });
                })()}
              </Stack>
            </Box>
          )}
        </Grid>
      </Grid>

      {/* Guardrail policy selector drawer */}
      <Drawer
        anchor="right"
        open={drawerOpen}
        onClose={() => setDrawerOpen(false)}
      >
        <Box
          sx={{
            width: { xs: '100vw', sm: 450, md: 600 },
            maxWidth: '100vw',
            p: 2,
          }}
        >
          <Box
            sx={{
              display: 'flex',
              alignItems: 'flex-start',
              justifyContent: 'space-between',
              gap: 1,
            }}
          >
            <Stack spacing={0.5}>
              <Typography variant="subtitle1">
                <FormattedMessage
                  id="aiWorkspace.pages.appShell.appShellPages.proxies.LLMProxyGuardrailsTab.guardrail.policies"
                  defaultMessage="Guardrails"
                />
              </Typography>
              <Typography variant="body2" color="text.secondary">
                <FormattedMessage
                  id="aiWorkspace.pages.appShell.appShellPages.proxies.LLMProxyGuardrailsTab.choose.a.guardrail.to.configure.advanced.options"
                  defaultMessage={
                    'Choose a guardrail to configure advanced options.'
                  }
                />
              </Typography>
            </Stack>
            <IconButton
              size="small"
              aria-label="Close guardrail drawer"
              onClick={() => setDrawerOpen(false)}
            >
              <X size={18} />
            </IconButton>
          </Box>

          <SecretReferenceNote sx={{ mt: 1.5 }} />

          <Divider sx={{ my: 2 }} />

          <Stack spacing={3}>
            <Box>
              {/* The shared guardrails context only supplies display names, so
                  neither its loading nor its error state gates the drawer — the
                  drawer's own two sources report themselves below. */}
              {(
                <>
                  {!isDetailView ? (
                    <>
                      <Box sx={{ mt: 1 }}>
                        <PolicyCategorySelector
                          value={selectedCategories}
                          onChange={setSelectedCategories}
                        />
                      </Box>

                      <TextField
                        size="small"
                        fullWidth
                        placeholder="Search guardrails"
                        value={guardrailSearchQuery}
                        onChange={(e) =>
                          setGuardrailSearchQuery(e.target.value)
                        }
                        sx={{ mt: 1 }}
                        slotProps={{
                          input: {
                            startAdornment: (
                              <InputAdornment position="start">
                                <Search size={16} />
                              </InputAdornment>
                            ),
                          },
                        }}
                      />
                      <Stack spacing={1.25} sx={{ mt: 1 }}>
                        {!drawerItemsLoading && drawerGuardrailsError && (
                          <PartialLoadWarning
                            message="Policy Hub policies could not be loaded. Only custom policies are listed."
                            onRetry={() => {
                              void fetchDrawerGuardrails(selectedCategories);
                              void refreshGuardrails();
                            }}
                          />
                        )}
                        {!drawerItemsLoading && customPoliciesError && (
                          <PartialLoadWarning
                            message="Custom policies could not be loaded. Only Policy Hub policies are listed."
                            onRetry={() => {
                              void fetchCustomPolicies();
                            }}
                          />
                        )}
                        {drawerItemsLoading ? (
                          <Box sx={{ display: 'flex', alignItems: 'center', gap: 2, py: 2 }}>
                            <CircularProgress size={16} />
                            <Typography variant="body2" color="text.secondary">Loading...</Typography>
                          </Box>
                        ) : drawerItems
                          .filter((g) => {
                            if (!guardrailSearchQuery.trim()) return true;
                            const query = guardrailSearchQuery.toLowerCase();
                            return (
                              g.displayName?.toLowerCase().includes(query) ||
                              g.name.toLowerCase().includes(query)
                            );
                          })
                          .map((guardrail) => {
                            const isSelected =
                              selectedGuardrail === guardrail.name;
                            return (
                              <Card
                                key={guardrail.name}
                                sx={{
                                  borderColor: isSelected
                                    ? 'primary.main'
                                    : 'divider',
                                  boxShadow: isSelected
                                    ? '0 6px 18px rgba(0,0,0,0.12)'
                                    : 'none',
                                }}
                              >
                                <Box sx={{ p: 1 }}>
                                  <ListItemButton
                                    selected={isSelected}
                                    onClick={() => handleGuardrailClick(guardrail)}
                                    sx={{
                                      p: 0.75,
                                      borderRadius: 1,
                                      '&.Mui-selected': {
                                        backgroundColor: 'transparent',
                                      },
                                    }}
                                  >
                                    <Box
                                      sx={{
                                        display: 'flex',
                                        alignItems: 'center',
                                        justifyContent: 'space-between',
                                        width: '100%',
                                      }}
                                    >
                                      <Typography
                                        variant="body2"
                                        fontWeight={500}
                                      >
                                        {guardrail.displayName ||
                                          guardrail.name}
                                      </Typography>
                                      <Box sx={{ display: 'flex', alignItems: 'center', gap: 0.5 }}>
                                        {guardrail.provider && (
                                          <Chip
                                            label={guardrail.provider}
                                            size="small"
                                            variant="outlined"
                                            color="default"
                                          />
                                        )}
                                        <Chip
                                          label={toMajorVersionLabel(guardrail.version)}
                                          size="small"
                                          variant="outlined"
                                          color="default"
                                        />
                                      </Box>
                                    </Box>
                                  </ListItemButton>
                                </Box>
                              </Card>
                            );
                          })}
                      </Stack>

                    </>
                  ) : (
                    <Stack spacing={1.5} sx={{ mt: 1 }}>
                      <Box>
                        <Box sx={{ display: 'flex', alignItems: 'center', gap: 0.75 }}>
                          <Typography variant="subtitle2">
                            {selectedGuardrailPolicy?.displayName ||
                              selectedGuardrailPolicy?.name}
                          </Typography>
                          {Boolean(selectedGuardrailPolicy?.isCustomPolicy) && (
                            <Chip label="Custom" size="small" variant="outlined" color="primary" />
                          )}
                        </Box>
                        <Typography variant="caption" color="text.secondary">
                          {selectedGuardrailPolicy?.version &&
                            toMajorVersionLabel(selectedGuardrailPolicy.version)}
                        </Typography>
                      </Box>
                      <Card>
                        <CardContent sx={{ p: 2 }}>
                          {definitionLoading ? (
                            <Box
                              sx={{
                                display: 'flex',
                                alignItems: 'center',
                                gap: 2,
                              }}
                            >
                              <CircularProgress size={20} />
                              <Typography
                                variant="body2"
                                color="text.secondary"
                              >
                                <FormattedMessage
                                  id="aiWorkspace.pages.appShell.appShellPages.proxies.LLMProxyGuardrailsTab.loading.definition"
                                  defaultMessage={'Loading definition…'}
                                />
                              </Typography>
                            </Box>
                          ) : definitionError ? (
                            <ErrorAlert
                              error={new Error(definitionError)}
                              onRetry={handleRetryDefinition}
                            />
                          ) : policyDefinition ? (
                            <PolicyParameterEditor
                              policyDefinition={policyDefinition}
                              policyDisplayName={
                                selectedGuardrailPolicy?.displayName ||
                                selectedGuardrailPolicy?.name
                              }
                              existingValues={editingTarget ? guardrailSettings : undefined}
                              onCancel={() => setIsDetailView(false)}
                              onSubmit={handlePolicySubmit}
                              readOnly={isReadOnlyProxy}
                            />
                          ) : (
                            <Typography variant="body2" color="text.secondary">
                              <FormattedMessage
                                id="aiWorkspace.pages.appShell.appShellPages.proxies.LLMProxyGuardrailsTab.no.definition.available"
                                defaultMessage={'No definition available.'}
                              />
                            </Typography>
                          )}
                        </CardContent>
                      </Card>
                    </Stack>
                  )}
                </>
              )}
            </Box>

            {isDetailView &&
              !definitionLoading &&
              !definitionError &&
              !policyDefinition && (
                <Stack direction="row" spacing={1} justifyContent="flex-end">
                  <Button variant="text" onClick={() => setIsDetailView(false)}>
                    Back
                  </Button>
                </Stack>
              )}
          </Stack>
        </Box>
      </Drawer>
    </>
  );
}
