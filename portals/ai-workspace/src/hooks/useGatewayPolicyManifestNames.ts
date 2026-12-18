/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 * Licensed under the Apache License, Version 2.0.
 */

import { useEffect, useState } from 'react';
import { getGatewayPolicyManifest } from '../apis/gatewayPolicyApis';
import {
  getGatewayPolicyVersions,
  type GatewayPolicyVersions,
} from '../utils/policyCompatibility';
import { logger } from '../utils/logger';

interface UseGatewayPolicyManifestNamesResult {
  /**
   * Policies installed on the gateway with their versions, keyed by
   * normalized name. `null` while loading, when no gateway was given, or when
   * the manifest could not be read — callers should treat `null` as "unknown"
   * rather than "no policies installed" and skip flagging anything as missing
   * in that case.
   */
  policyVersions: GatewayPolicyVersions | null;
  isLoading: boolean;
  error: Error | null;
}

/**
 * Module-level cache so repeat mounts for the same gateway (re-expanding a
 * card, navigating away and back to a deploy page) don't re-fetch its
 * manifest every time — a deploy page can render one card per gateway, each
 * independently calling this hook. Short TTL rather than session-lived: a
 * custom policy synced to the gateway elsewhere (Gateway Policies tab) should
 * show up here again within a bounded window, not only after a full reload.
 */
const MANIFEST_CACHE_TTL_MS = 60_000;

interface CacheEntry {
  versions: GatewayPolicyVersions;
  expiresAt: number;
}

const manifestCache = new Map<string, CacheEntry>();
const inFlightRequests = new Map<string, Promise<GatewayPolicyVersions>>();

const getFreshCachedVersions = (gatewayId: string): GatewayPolicyVersions | null => {
  const entry = manifestCache.get(gatewayId);
  if (!entry || Date.now() >= entry.expiresAt) return null;
  return entry.versions;
};

/** Fetches (and caches/dedupes) the installed policy versions for one gateway. */
const fetchPolicyVersions = (gatewayId: string): Promise<GatewayPolicyVersions> => {
  const cached = getFreshCachedVersions(gatewayId);
  if (cached) return Promise.resolve(cached);

  const inFlight = inFlightRequests.get(gatewayId);
  if (inFlight) return inFlight;

  const request = getGatewayPolicyManifest(gatewayId)
    .then((manifest) => {
      const versions = getGatewayPolicyVersions(manifest.policies ?? []);
      manifestCache.set(gatewayId, { versions, expiresAt: Date.now() + MANIFEST_CACHE_TTL_MS });
      return versions;
    })
    .finally(() => {
      inFlightRequests.delete(gatewayId);
    });

  inFlightRequests.set(gatewayId, request);
  return request;
};

/**
 * Reads the policy manifest for a single gateway and reduces it to the
 * installed policy versions. Pass `null` to skip the fetch (e.g. while the
 * caller has nothing to compare against, or lacks the read scope).
 */
export function useGatewayPolicyManifestNames(
  gatewayId: string | null
): UseGatewayPolicyManifestNamesResult {
  const initialCached = gatewayId ? getFreshCachedVersions(gatewayId) : null;
  const [policyVersions, setPolicyVersions] = useState<GatewayPolicyVersions | null>(
    initialCached
  );
  const [isLoading, setIsLoading] = useState(Boolean(gatewayId) && !initialCached);
  const [error, setError] = useState<Error | null>(null);

  useEffect(() => {
    if (!gatewayId) {
      setPolicyVersions(null);
      setIsLoading(false);
      setError(null);
      return;
    }

    const cached = getFreshCachedVersions(gatewayId);
    if (cached) {
      setPolicyVersions(cached);
      setIsLoading(false);
      setError(null);
      return;
    }

    let cancelled = false;
    setIsLoading(true);
    setError(null);

    fetchPolicyVersions(gatewayId)
      .then((versions) => {
        if (cancelled) return;
        setPolicyVersions(versions);
      })
      .catch((err) => {
        if (cancelled) return;
        logger.error(`Failed to load policy manifest for gateway ${gatewayId}:`, err);
        setError(
          err instanceof Error ? err : new Error('Failed to load gateway policy manifest')
        );
        setPolicyVersions(null);
      })
      .finally(() => {
        if (!cancelled) setIsLoading(false);
      });

    return () => {
      cancelled = true;
    };
  }, [gatewayId]);

  return { policyVersions, isLoading, error };
}
