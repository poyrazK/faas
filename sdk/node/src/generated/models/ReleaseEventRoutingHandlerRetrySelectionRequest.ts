/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRoutingRetryBatchHandlerRequest } from './ReleaseEventRoutingRetryBatchHandlerRequest.js';
/**
 * Confirms the batch positions selected for handler replay.
 */
export type ReleaseEventRoutingHandlerRetrySelectionRequest = {
  /**
   * Unique request key scoped to this retry batch and actor.
   */
  idempotency_key: string;
  /**
   * Exact handler retry objects from distinct positions in the routing batch.
   */
  items: Array<ReleaseEventRoutingRetryBatchHandlerRequest>;
};

