/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 * Licensed under the Apache License, Version 2.0.
 */

import type { AIEntityType } from '../contexts/AIEntitiesContext';
import type { GatewayManifestPolicy } from '../apis/gatewayPolicyApis';
import type {
  AgentProxy,
  Application,
  LLMProvider,
  MCPServer,
  Proxy,
} from './types';

type PolicyBearingEntity =
  | LLMProvider
  | Proxy
  | MCPServer
  | AgentProxy
  | Application;

const normalizePolicyName = (name: string): string => name.trim().toLowerCase();

interface ParsedPolicyVersion {
  major: number;
  minor: number;
}

/** Patch versions are accepted but not captured; the checks never compare them. */
const POLICY_VERSION_PATTERN = /^v?(\d+)(?:\.(\d+))?(?:\.\d+)?$/i;

/**
 * Parses policy versions in the forms used across AI Workspace: `v1` (saved on
 * artifacts), `1.6` (Policy Hub) and `v1.1.0` (gateway manifest). A missing
 * minor counts as 0.
 */
export function parsePolicyVersion(raw?: string | null): ParsedPolicyVersion | null {
  const match = raw?.trim().match(POLICY_VERSION_PATTERN);
  if (!match) return null;
  return { major: Number(match[1]), minor: Number(match[2] ?? 0) };
}

/** Display label for a policy version: its major version, e.g. `v1`. */
export function toMajorVersionLabel(raw?: string | null): string {
  if (!raw?.trim()) return 'v0';
  const parsed = parsePolicyVersion(raw);
  return parsed ? `v${parsed.major}` : raw.trim();
}

export interface EntityPolicyRef {
  name: string;
  version?: string;
}

/** Installed policy versions on a gateway, keyed by normalized policy name. */
export type GatewayPolicyVersions = Map<string, string[]>;

interface HubPolicyVersion {
  version: string;
  displayName?: string;
}

/** Latest Policy Hub version of each policy, keyed by normalized policy name. */
export type HubLatestVersions = Map<string, HubPolicyVersion>;

export interface PolicyVersionIssue {
  displayName: string;
  requiredMajor: number | null;
  installedVersion?: string;
}

const addPolicyRefs = (
  refs: Map<string, EntityPolicyRef>,
  policies: ReadonlyArray<{ name?: string; version?: string }> | undefined
): void => {
  for (const policy of policies ?? []) {
    if (!policy?.name) continue;
    const major = parsePolicyVersion(policy.version)?.major ?? '';
    const key = `${normalizePolicyName(policy.name)}|${major}`;
    if (!refs.has(key)) refs.set(key, { name: policy.name, version: policy.version });
  }
};

/**
 * Every policy attached to an AI entity with its saved version, deduplicated
 * by name and major version. Shared across LLM Providers, LLM Proxies, MCP
 * Proxies and Agent Proxies so gateway-compatibility checks stay in one place
 * instead of being reimplemented per entity kind.
 *
 * Each entity kind stores its policies in its own shape (see `utils/types.ts`),
 * so this is a switch rather than one shared field access:
 *   - LLM Provider / LLM Proxy: `globalPolicies` + `operationPolicies`, plus
 *     the legacy `policies` list — still actively populated/edited by
 *     ServiceProviderGuardrailsTab/LLMProxyGuardrailsTab alongside
 *     `globalPolicies`, so an entity can carry guardrails there and nowhere
 *     else.
 *   - MCP Proxy: a single `policies` list (typed `unknown[]` at rest, but
 *     always `{ name, version, params? }` on the wire)
 *   - Agent Proxy: `a2a.operationConfigs.policies` (agent-wide),
 *     `a2a.operationConfigs.operations[].policies` (per-operation), and
 *     `a2a.agentCard.public.policies` (public Agent Card — a distinct third
 *     bucket edited separately in AgentProxyGuardrailsTab)
 *   - Application (Gen AI application): no policy attachments of its own —
 *     reports none.
 */
export function getEntityPolicyRefs(
  entityType: AIEntityType | null,
  entity: PolicyBearingEntity | null
): EntityPolicyRef[] {
  if (!entity) return [];

  const refs = new Map<string, EntityPolicyRef>();

  switch (entityType) {
    case 'llm-provider':
    case 'llm-proxy': {
      const policyEntity = entity as LLMProvider | Proxy;
      addPolicyRefs(refs, policyEntity.globalPolicies);
      addPolicyRefs(refs, policyEntity.operationPolicies);
      addPolicyRefs(refs, policyEntity.policies);
      break;
    }
    case 'mcp-server': {
      const server = entity as MCPServer;
      addPolicyRefs(
        refs,
        server.policies as ReadonlyArray<{ name?: string; version?: string }> | undefined
      );
      break;
    }
    case 'agent-proxy': {
      const agentProxy = entity as AgentProxy;
      const operationConfigs = agentProxy.a2a?.operationConfigs;
      addPolicyRefs(refs, operationConfigs?.policies);
      for (const operation of operationConfigs?.operations ?? []) {
        addPolicyRefs(refs, operation.policies);
      }
      addPolicyRefs(refs, agentProxy.a2a?.agentCard?.public?.policies);
      break;
    }
    case 'application':
    default:
      break;
  }

  return [...refs.values()];
}

export function getGatewayPolicyVersions(
  manifestPolicies: GatewayManifestPolicy[]
): GatewayPolicyVersions {
  const versions: GatewayPolicyVersions = new Map();
  for (const policy of manifestPolicies) {
    const key = normalizePolicyName(policy.name);
    versions.set(key, [...(versions.get(key) ?? []), policy.version]);
  }
  return versions;
}

export function getHubLatestVersions(
  policies: ReadonlyArray<{ name: string; version: string; displayName?: string }>
): HubLatestVersions {
  return new Map(
    policies.map((policy) => [
      normalizePolicyName(policy.name),
      { version: policy.version, displayName: policy.displayName },
    ])
  );
}

/**
 * Compares the entity's policies with what a gateway has installed.
 * `missing`: the gateway has no policy with that name, or none with the saved
 * major version, so the gateway would reject the deployment.
 * `older`: the gateway's highest installed minor within that major is behind
 * Policy Hub's latest of the same major. Patch versions are not compared, and
 * policies without a Policy Hub entry are only checked for presence.
 */
export function checkGatewayPolicyCompatibility(
  refs: EntityPolicyRef[],
  gatewayPolicies: GatewayPolicyVersions,
  hubLatest: HubLatestVersions
): { missing: PolicyVersionIssue[]; older: PolicyVersionIssue[] } {
  const missing: PolicyVersionIssue[] = [];
  const older: PolicyVersionIssue[] = [];

  for (const ref of refs) {
    const key = normalizePolicyName(ref.name);
    const hubEntry = hubLatest.get(key);
    const requiredMajor = parsePolicyVersion(ref.version)?.major ?? null;
    const issue = {
      displayName: hubEntry?.displayName || ref.name.trim(),
      requiredMajor,
    };

    const installed = gatewayPolicies.get(key) ?? [];
    if (installed.length === 0) {
      missing.push(issue);
      continue;
    }
    if (requiredMajor === null) continue;

    // Highest installed minor within the saved major.
    let newest: { raw: string; minor: number } | null = null;
    for (const raw of installed) {
      const parsed = parsePolicyVersion(raw);
      if (parsed?.major === requiredMajor && (!newest || parsed.minor > newest.minor)) {
        newest = { raw, minor: parsed.minor };
      }
    }
    if (!newest) {
      missing.push(issue);
      continue;
    }

    const latest = parsePolicyVersion(hubEntry?.version);
    if (latest?.major === requiredMajor && latest.minor > newest.minor) {
      older.push({ ...issue, installedVersion: newest.raw });
    }
  }

  return { missing, older };
}

export interface PolicyDetailGroup {
  label: string;
  lines: string[];
}

export interface PolicyCompatibilityMessage {
  severity: 'error' | 'warning';
  chipLabel: string;
  title: string;
  description: string;
  /** Every missing and older policy, grouped by kind; empty when all are named in the title. */
  detailGroups: PolicyDetailGroup[];
}

/** Up to this many policies are named inline; more are summarized with a count. */
const INLINE_POLICY_LIMIT = 2;

const formatMissingInline = (issue: PolicyVersionIssue): string =>
  issue.requiredMajor === null ? issue.displayName : `${issue.displayName} v${issue.requiredMajor}`;

const formatMissingDetail = (issue: PolicyVersionIssue): string =>
  issue.requiredMajor === null ? issue.displayName : `${issue.displayName} (v${issue.requiredMajor})`;

const formatOlder = (issue: PolicyVersionIssue): string =>
  `${issue.displayName} (${issue.installedVersion})`;

/**
 * Chip and banner content for one gateway card: one sentence naming what is
 * missing and/or older, followed by the advice for each. Missing policies make
 * the banner red; older versions alone keep it amber.
 */
export function buildPolicyCompatibilityMessage(
  missing: PolicyVersionIssue[],
  older: PolicyVersionIssue[],
  entityTypeLabel: string
): PolicyCompatibilityMessage | null {
  const issueCount = missing.length + older.length;
  if (issueCount === 0) return null;

  const clauses: string[] = [];
  const advice: string[] = [];
  const missingInline = missing.length <= INLINE_POLICY_LIMIT;
  const olderInline = older.length <= INLINE_POLICY_LIMIT;

  if (missing.length > 0) {
    clauses.push(
      missingInline
        ? `doesn't have ${missing.map(formatMissingInline).join(' and ')}`
        : `is missing ${missing.length} policies used by this ${entityTypeLabel}`
    );
    advice.push('Install the missing policies on the gateway to enable deployment.');
  }

  if (older.length > 0) {
    clauses.push(
      olderInline
        ? `has ${older.length === 1 ? 'an older version' : 'older versions'} of ${older.map(formatOlder).join(' and ')}`
        : `has older versions of ${older.length} policies`
    );
    advice.push("Features added in newer versions won't take effect.");
  }

  // Once either kind is summarized by a count, the details list every policy of both kinds.
  const detailGroups: PolicyDetailGroup[] = [];
  if (!missingInline || !olderInline) {
    if (missing.length > 0) detailGroups.push({ label: 'Missing', lines: missing.map(formatMissingDetail) });
    if (older.length > 0) detailGroups.push({ label: 'Older versions', lines: older.map(formatOlder) });
  }

  // A comma keeps "A and B, and has …" readable when the missing part is already a pair.
  const joiner = missingInline && missing.length > 1 ? ', and ' : ' and ';

  return {
    severity: missing.length > 0 ? 'error' : 'warning',
    chipLabel: `${issueCount} policy ${issueCount === 1 ? 'issue' : 'issues'}`,
    title: `This gateway ${clauses.join(joiner)}.`,
    description: advice.join(' '),
    detailGroups,
  };
}

/** Human-readable label for an AI entity kind, for use in compatibility messaging. */
export function getAIEntityTypeLabel(entityType: AIEntityType | null): string {
  switch (entityType) {
    case 'llm-provider':
      return 'LLM Provider';
    case 'llm-proxy':
      return 'LLM Proxy';
    case 'mcp-server':
      return 'MCP Proxy';
    case 'agent-proxy':
      return 'Agent Proxy';
    case 'application':
      return 'Application';
    default:
      return 'artifact';
  }
}
