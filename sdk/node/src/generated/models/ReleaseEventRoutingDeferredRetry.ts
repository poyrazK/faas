/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Latest saved capacity-deferred retry for this approved item.
 */
export type ReleaseEventRoutingDeferredRetry = {
  state: 'waiting' | 'queued' | 'stopped';
  /**
   * Reason a deferred retry stopped.
   */
  reason?: 'receipt_expired' | 'route_changed' | 'authorization_changed' | 'attempt_changed';
};

