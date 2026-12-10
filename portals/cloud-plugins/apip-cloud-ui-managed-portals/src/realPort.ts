/*
 * Copyright (c) 2026, WSO2 LLC (http://www.wso2.com). All Rights Reserved.
 *
 * This software is the property of WSO2 LLC and its suppliers, if any.
 * Dissemination of any information or reproduction of any material contained
 * herein in any form is strictly forbidden, unless permitted by WSO2 expressly.
 * You may not alter or remove any copyright or other notice from copies of this content.
 */

// PortalPort backed by apip-platform-api via the console BFF's same-origin proxy.

import type {
  CreateManagedPortalInput,
  ManagedPortal,
  ManagedPortalChange,
  ManagedPortalChangeError,
  ManagedPortalChangeOp,
  ManagedPortalOperation,
  ManagedPortalStatus,
  OrgEnvironment,
  PortalPort,
  UpdateManagedPortalInput,
} from './types';
import { CHANGE_FAILED_FALLBACK } from './utils/change';

const CSRF_HEADER = 'X-Requested-By';
const CSRF_HEADER_VALUE = 'api-control-plane';
const ORG_HEADER = 'X-Org-Id';

// Bounded so a stalled BFF request can't leave UI mutations pending indefinitely.
const REQUEST_TIMEOUT_MS = 30_000;

// A create can outlast the gateway's request timeout while the backend carries
// on and finishes it, so a timed-out create is followed by polling for the
// portal instead of being reported as a failure straight away.
const CREATE_SETTLE_WINDOW_MS = 90_000;
const CREATE_SETTLE_INTERVAL_MS = 3_000;
const CREATE_STILL_RUNNING_MESSAGE =
  'The portal is taking longer than expected to create. Check the portal list again in a few minutes.';

/** Error from a platform-api call, with the HTTP status when the server answered. */
class RequestError extends Error {
  constructor(
    message: string,
    readonly status?: number,
    readonly timedOut = false
  ) {
    super(message);
    this.name = 'RequestError';
  }
}

/** Whether a create failed only because the request ran out of time. */
function isTimeout(err: unknown): boolean {
  return err instanceof RequestError && (err.timedOut || err.status === 504);
}

/** Whether a poll error will not clear by waiting, so the poll should stop and report it. */
function isPermanentPollError(err: unknown): boolean {
  if (!(err instanceof RequestError) || err.status === undefined) return false;
  return err.status >= 400 && err.status < 500 && ![404, 408, 429].includes(err.status);
}

type WindowRuntimeConfig = Partial<{
  platformApiBaseUrl: string;
  PLATFORM_API_BASE_URL: string;
  platformApiVersion: string;
  PLATFORM_API_VERSION: string;
}>;

function windowConfig(): WindowRuntimeConfig {
  if (typeof window === 'undefined') return {};
  const w = window as unknown as {
    __RUNTIME_CONFIG__?: WindowRuntimeConfig;
    config?: WindowRuntimeConfig;
  };
  return { ...(w.__RUNTIME_CONFIG__ ?? {}), ...(w.config ?? {}) };
}

/** Same-origin request base for platform-api calls, or null when unconfigured (tests fall back to mock). */
export function resolveApiBase(): string | null {
  const cfg = windowConfig();
  const base = cfg.platformApiBaseUrl || cfg.PLATFORM_API_BASE_URL || '';
  if (!base) return null;
  const version = cfg.platformApiVersion || cfg.PLATFORM_API_VERSION || 'v0.9';
  return `${base}/api/${version}`;
}

async function request<T>(
  base: string,
  orgRef: string,
  method: string,
  path: string,
  body?: unknown
): Promise<T> {
  return (await send<T>(base, orgRef, method, path, body)).body;
}

/** Like `request`, with the response's status; a 2xx with no body has none. */
async function send<T>(
  base: string,
  orgRef: string,
  method: string,
  path: string,
  body?: unknown
): Promise<{ status: number; body: T }> {
  const mutating = method !== 'GET';
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), REQUEST_TIMEOUT_MS);
  let response: Response;
  try {
    response = await fetch(`${base}${path}`, {
      method,
      credentials: 'same-origin',
      signal: controller.signal,
      headers: {
        Accept: 'application/json',
        [ORG_HEADER]: orgRef,
        ...(body !== undefined ? { 'Content-Type': 'application/json' } : {}),
        ...(mutating ? { [CSRF_HEADER]: CSRF_HEADER_VALUE } : {}),
      },
      ...(body !== undefined ? { body: JSON.stringify(body) } : {}),
    });
  } catch (err) {
    if ((err as { name?: string }).name === 'AbortError') {
      throw new RequestError(`Request timed out after ${REQUEST_TIMEOUT_MS / 1000}s`, undefined, true);
    }
    throw err;
  } finally {
    clearTimeout(timeout);
  }

  if (!response.ok) {
    let message = `Request failed (${response.status})`;
    try {
      const errBody = (await response.json()) as {
        message?: string;
        description?: string;
        error?: string;
      };
      message = errBody.description || errBody.message || errBody.error || message;
    } catch {
      // Non-JSON body; keep the status-based message.
    }
    throw new RequestError(message, response.status);
  }

  const text = response.status === 204 ? '' : await response.text();
  return { status: response.status, body: (text.trim() === '' ? undefined : JSON.parse(text)) as T };
}

// Wire shapes match the plugin's OAS.
type WirePortal = {
  id?: string;
  handle?: string;
  name: string;
  description?: string | null;
  url?: string;
  loginEnvironment?: string;
  selfSignup?: boolean;
  status?: string;
  change?: { op?: string; loginEnvironment?: string; selfSignup?: boolean };
  lastChangeError?: { op?: string; loginEnvironment?: string; selfSignup?: boolean; message?: string; at?: string };
  lastOperation?: { type?: string; action?: string; state?: string; reason?: string; at?: string };
  updatedAt?: string;
};
type WirePortalList = { count?: number; list?: WirePortal[] };

/**
 * The backend enum is `pending | active | failed`. An unknown value from a
 * newer backend surfaces as undefined so the UI treats it as "no status
 * signal" rather than throwing; the row still renders with a working Visit
 * button (see fallback in ManagedPortalsList).
 */
function normalizeStatus(raw?: string): ManagedPortalStatus | undefined {
  if (raw === 'pending' || raw === 'active' || raw === 'failed' || raw === 'deleting') return raw;
  return undefined;
}

/** An unknown change kind from a newer backend reads as no change: the row says "Updating" generically. */
function normalizeChangeOp(raw?: string): ManagedPortalChangeOp | undefined {
  if (raw === 'loginEnvironment' || raw === 'selfSignup' || raw === 'rotateKey') return raw;
  return undefined;
}

/**
 * The last operation. One of an unknown type or state from a newer backend
 * reads as none, so the portal falls back to its status; an unknown action
 * reads as a generic update.
 */
function operationFromWire(w: WirePortal['lastOperation']): ManagedPortalOperation | undefined {
  if (!w) return undefined;
  const type = w.type === 'create' || w.type === 'update' || w.type === 'delete' ? w.type : undefined;
  const state = w.state === 'inProgress' || w.state === 'succeeded' || w.state === 'failed' ? w.state : undefined;
  if (!type || !state) return undefined;
  const action = w.action === 'edit' ? 'edit' : normalizeChangeOp(w.action);
  return { type, action: type === 'update' ? action : undefined, state, reason: w.reason?.trim() || undefined, at: w.at };
}

function changeFromWire(w: WirePortal['change']): ManagedPortalChange | undefined {
  const op = normalizeChangeOp(w?.op);
  if (!op) return undefined;
  return { op, loginEnvironment: w?.loginEnvironment, selfSignup: w?.selfSignup };
}

/** Message for a failed change the backend sent without one. */
export const CHANGE_FAILED_FALLBACK_MESSAGE = CHANGE_FAILED_FALLBACK;

/**
 * Any lastChangeError means the last change failed, so it is kept even when
 * its kind is unknown to this UI or its message is empty.
 */
function changeErrorFromWire(w: WirePortal['lastChangeError']): ManagedPortalChangeError | undefined {
  if (!w) return undefined;
  return {
    op: normalizeChangeOp(w.op),
    loginEnvironment: w.loginEnvironment,
    selfSignup: w.selfSignup,
    message: w.message?.trim() || CHANGE_FAILED_FALLBACK_MESSAGE,
    at: w.at,
  };
}

// `name` is the value loginEnvironment expects; other response fields are ignored.
type WireEnvironment = { name?: string; displayName?: string; isProduction?: boolean };
type WireEnvironmentList = { count?: number; list?: WireEnvironment[] };

function fromWire(w: WirePortal): ManagedPortal {
  const identifier = w.id ?? w.handle;
  if (!identifier) {
    throw new Error('Portal response is missing both id and handle');
  }
  return {
    id: identifier,
    handle: w.handle ?? identifier,
    name: w.name,
    description: w.description ?? undefined,
    url: w.url,
    loginEnvironment: w.loginEnvironment,
    selfSignup: w.selfSignup,
    status: normalizeStatus(w.status),
    change: changeFromWire(w.change),
    lastChangeError: changeErrorFromWire(w.lastChangeError),
    lastOperation: operationFromWire(w.lastOperation),
    updatedAt: w.updatedAt,
  };
}

/**
 * Polls for a portal whose create timed out, returning it once it exists or null
 * when the window passes without it.
 */
async function awaitCreatedPortal(base: string, orgHandle: string, handle: string): Promise<ManagedPortal | null> {
  const deadline = Date.now() + CREATE_SETTLE_WINDOW_MS;
  for (;;) {
    try {
      const body = await request<WirePortal>(
        base,
        orgHandle,
        'GET',
        `/managed-api-portals/${encodeURIComponent(handle)}`
      );
      return fromWire(body);
    } catch (err) {
      // Only a server answer that can change by waiting keeps the poll going;
      // anything else is reported as it is.
      if (!(err instanceof RequestError) || isPermanentPollError(err)) throw err;
    }
    const remaining = deadline - Date.now();
    if (remaining <= 0) return null;
    await new Promise((resolve) => setTimeout(resolve, Math.min(CREATE_SETTLE_INTERVAL_MS, remaining)));
  }
}

/** PortalPort backed by the BFF proxy at `base`, scoped to `orgHandle` via the X-Org-Id header. */
export function createRealPortalPort(base: string, orgHandle: string): PortalPort {
  const url = (id: string) => `/managed-api-portals/${encodeURIComponent(id)}`;
  return {
    async list() {
      const body = await request<WirePortalList>(base, orgHandle, 'GET', '/managed-api-portals');
      return (body.list ?? []).map(fromWire);
    },
    async get(id: string) {
      const body = await request<WirePortal>(base, orgHandle, 'GET', url(id));
      return fromWire(body);
    },
    async create(input: CreateManagedPortalInput) {
      try {
        const body = await request<WirePortal>(base, orgHandle, 'POST', '/managed-api-portals', {
          handle: input.handle,
          name: input.name,
          description: input.description,
          loginEnvironment: input.loginEnvironment,
          selfSignup: input.selfSignup,
        });
        return fromWire(body);
      } catch (err) {
        if (!isTimeout(err) || !input.handle) throw err;
        const portal = await awaitCreatedPortal(base, orgHandle, input.handle);
        if (portal) return portal;
        throw new Error(CREATE_STILL_RUNNING_MESSAGE);
      }
    },
    async update(id: string, input: UpdateManagedPortalInput) {
      const body = await request<WirePortal>(base, orgHandle, 'PUT', url(id), {
        name: input.name,
        description: input.description,
        loginEnvironment: input.loginEnvironment,
        selfSignup: input.selfSignup,
      });
      return fromWire(body);
    },
    async remove(id: string) {
      // 204: deleted. 202: the cloud's orchestrator tears it down, and the portal
      // reads as deleting until it is gone.
      const res = await send<{ status?: string } | undefined>(base, orgHandle, 'DELETE', url(id));
      return { pending: res.status === 202 || res.body?.status === 'deleting' };
    },
    async listEnvironments(): Promise<OrgEnvironment[]> {
      // Sibling endpoint reached via the same BFF proxy and org-id header as the portal calls.
      const body = await request<WireEnvironmentList>(base, orgHandle, 'GET', '/environments');
      return (body.list ?? [])
        .filter((e): e is WireEnvironment & { name: string } => typeof e.name === 'string' && e.name.length > 0)
        .map((e) => ({ name: e.name, displayName: e.displayName, isProduction: e.isProduction }));
    },
  };
}
