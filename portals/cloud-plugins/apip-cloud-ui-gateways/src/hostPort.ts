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

/**
 * Hand-mirrors the host Port from api-platform's portal `src/hostPort.tsx`
 * (`AIWorkspaceHostPort` / `CloudHostPort` — same shape) — api-platform and
 * apim-saas are separate git repos, so this type is duplicated by hand (small,
 * stable, rarely-changing) rather than imported. This package only ever
 * receives a value of this shape as a plain prop; never a shared React Context.
 */
export type NotifySeverity = 'success' | 'info' | 'warning' | 'error';

/**
 * A same-origin, host-authenticated call to platform-api. `path` is relative to
 * the API base (e.g. `/managed-gateways`); the host prepends its proxy base,
 * attaches the bearer/CSRF as its transport requires, and resolves JSON — or
 * `undefined` for a 204/205 or an empty successful body — rejecting with an
 * `Error` on failure. Feature code never sees a token or a base URL. The
 * resolved type includes `undefined` so callers narrow before dereferencing an
 * empty response.
 */
export type ApiFetch = <T = unknown>(
  method: string,
  path: string,
  body?: unknown
) => Promise<T | undefined>;

/**
 * One gateway release the Quick Start step can offer a download for, keyed by
 * `type` since the AI gateway and the regular/event gateway ship as separate
 * artifacts. Mirrors AI Workspace's own `GatewayVersionEntry`
 * (`src/config.env.ts`) so the two hosts can feed this from whatever each
 * already has — AI Workspace from its existing `PLATFORM_GATEWAY_VERSIONS`,
 * API Control Plane from its own runtime config — without this package caring
 * which.
 */
export type GatewayVersionEntry = {
  type: 'ai' | 'regular' | 'event';
  version: string;
  /** Release tag, e.g. `v1.2.0`. Defaults to `v${version}` when omitted. */
  latestVersion?: string;
  /** Zip/folder version when it differs from `version` (rare). */
  distVersion?: string;
  channel: 'STS' | 'LTS';
};

/**
 * The gateway quotas this feature may ask about. Each hosting kind is capped
 * separately, so a control committing to one kind asks about that kind;
 * `gateways` answers the broader "may any gateway be created" for a control
 * that only opens the choice, and is false only once no kind has room.
 */
export type GatewayLimitComponent = 'gateways' | 'managedGateways' | 'selfHostedGateways';

/**
 * The signed-in user's permissions, as the host answers them. `canAny` takes an
 * operation's accepted-scope list — the cloud spec's any-of list, `:manage`
 * scopes included — and says whether the user may be offered it. Mirrors the
 * host's `PermissionsPort`. Not a security boundary: platform-api decides.
 */
export type PermissionsPort = {
  canAny: (scopes: readonly string[]) => boolean;
};

export type AIWorkspaceHostPort = {
  orgHandle: string;
  projectHandle?: string;
  navigate: (path: string) => void;
  notify: (message: string, severity?: NotifySeverity) => void;
  apiFetch: ApiFetch;
  /** Available release versions per gateway type, for the self-hosted Quick Start panel. */
  gatewayVersions: GatewayVersionEntry[];
  /**
   * `host:port` a self-hosted gateway's controller dials to reach the control plane, shown in
   * the setup commands. Falls back to this page's own host when the host does not supply it.
   */
  controlPlaneHost?: string;
  /**
   * Moesif analytics for self-hosted gateways, when the organization has it: the address
   * gateways publish to, and a read of an environment's collector key. `collectorKey` must
   * keep its identity across renders.
   */
  moesifAnalytics?: {
    ingestUrl: string;
    collectorKey: (environment: string) => Promise<string>;
  };
  /**
   * Quota, when the mounting console tracks any. `refresh` after a create or
   * delete; `canCreate`/`limitMessage` gate this feature's own create button.
   * Optional: a host without entitlements omits it and nothing is capped.
   */
  /**
   * Tells the host that data it also caches has changed. This feature writes
   * through its own client, which the host's cache cannot see, so without it
   * the host's counts stay stale. Optional: a host that caches nothing omits it.
   */
  resources?: {
    invalidate: (resource: 'gateways') => void;
  };

  resourceLimits?: {
    refresh: () => void;
    canCreate?: (component: GatewayLimitComponent) => boolean;
    limitMessage?: (component: GatewayLimitComponent) => string;
    /**
     * The organization may not write at all — a different question from
     * whether it has room for one more gateway, and the one that governs
     * editing an existing one. `canCreate` already answers `false` while this
     * holds, so the create button needs nothing extra; an update has no count
     * to consult and so must read this directly.
     *
     * Optional, and `false` when absent: a host with no entitlement supplier
     * omits it and every control stays enabled exactly as before.
     */
    readOnly?: boolean;
    /** Why the organization is read-only; the host supplies the wording. */
    readOnlyMessage?: string;
  };
  /**
   * Optional: a host whose Port carries no permission check omits it and
   * nothing is gated — every control stays enabled exactly as before, and
   * platform-api still refuses what the user may not do. See `permissionsOf`
   * in `permissions.ts`.
   */
  permissions?: PermissionsPort;
  /**
   * Reports one use of an API Platform console feature, by its taxonomy code
   * (`apip.lifecycle.api-deploy-click`) and declared dimensions, so this page
   * reports what the built-in page it replaces would. Optional: a host that
   * reports no feature usage omits it, and nothing is reported.
   */
  trackFeature?: (code: string, dimensions?: Readonly<Record<string, string>>) => void;
};
