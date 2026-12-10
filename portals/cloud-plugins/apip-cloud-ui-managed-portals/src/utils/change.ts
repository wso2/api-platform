/*
 * Copyright (c) 2026, WSO2 LLC (http://www.wso2.com). All Rights Reserved.
 *
 * This software is the property of WSO2 LLC and its suppliers, if any.
 * Dissemination of any information or reproduction of any material contained
 * herein in any form is strictly forbidden, unless permitted by WSO2 expressly.
 * You may not alter or remove any copyright or other notice from copies of this content.
 */

import type { ManagedPortal, ManagedPortalOperation } from '../types';

/** Message for a failed change the backend sent without a reason. */
export const CHANGE_FAILED_FALLBACK = 'The last change to this portal did not complete. Try it again.';

/** Shown on a portal whose deletion failed, in place of the cloud's reason, which can name internal resources. */
export const DELETE_FAILED_MESSAGE = 'The portal could not be fully deleted. Delete it again to finish.';

/**
 * The portal's last operation. A backend that does not send lastOperation yet
 * sends `change` and `lastChangeError`; the operation is read from those.
 */
export function operationOf(portal: ManagedPortal): ManagedPortalOperation | undefined {
  if (portal.lastOperation) return portal.lastOperation;
  if (portal.status === 'pending' && portal.change) {
    return { type: 'update', action: portal.change.op, state: 'inProgress' };
  }
  if (portal.lastChangeError) {
    const e = portal.lastChangeError;
    return { type: 'update', action: e.op, state: 'failed', reason: e.message, at: e.at };
  }
  return undefined;
}

/** What a running background change is doing, for a pending portal's status. */
export function describeChange(op?: ManagedPortalOperation): string {
  switch (op?.action) {
    case 'loginEnvironment':
      return 'Changing the sign-in environment...';
    case 'selfSignup':
      return 'Changing sign-up...';
    case 'rotateKey':
      return 'Rotating the portal key...';
    default:
      return 'Updating portal...';
  }
}

/** A pending portal that existed before: its change, not its creation, is running. */
export function isBeingChanged(portal: ManagedPortal): boolean {
  const op = operationOf(portal);
  return portal.status === 'pending' && op?.type === 'update' && op.state === 'inProgress';
}

/**
 * The portal's last change failed, whatever state that left it in: still
 * failed, or active again with the change undone. Its reason, for the user.
 */
export function changeFailure(portal: ManagedPortal): { message: string; at?: string } | undefined {
  const op = operationOf(portal);
  if (op?.type !== 'update' || op.state !== 'failed') return undefined;
  return { message: op.reason?.trim() || CHANGE_FAILED_FALLBACK, at: op.at };
}

/** A failed portal whose last change failed: editing it repeats the change. */
export function changeFailed(portal: ManagedPortal): boolean {
  return portal.status === 'failed' && changeFailure(portal) !== undefined;
}

/** A failed portal whose deletion failed: deleting it again finishes the deletion; it is not editable. */
export function deleteFailed(portal: ManagedPortal): boolean {
  const op = operationOf(portal);
  return portal.status === 'failed' && op?.type === 'delete' && op.state === 'failed';
}

/** Why a failed portal failed, for the user; undefined when there is nothing to say. */
export function failureMessage(portal: ManagedPortal): string | undefined {
  if (portal.status !== 'failed') return undefined;
  if (deleteFailed(portal)) return DELETE_FAILED_MESSAGE;
  const change = changeFailure(portal);
  if (change) return change.message;
  const op = operationOf(portal);
  return op?.type === 'create' ? op.reason : undefined;
}
