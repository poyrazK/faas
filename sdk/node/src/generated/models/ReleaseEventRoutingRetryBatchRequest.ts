/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRoutingRecoveryRetryRequest } from './ReleaseEventRoutingRecoveryRetryRequest.js';
/**
 * Confirms the incident recovery items to retry in a saved routing batch.
 */
export type ReleaseEventRoutingRetryBatchRequest = {
  /**
   * Reuse this key with the same items in the same order to recover the same batch. Scoped to the confirming actor and incident.
   */
  idempotency_key: string;
  /**
   * Distinct attempts with exact acceptance timestamps at microsecond precision. Batches always wait when capacity is full.
   */
  items: Array<ReleaseEventRoutingRecoveryRetryRequest>;
};

