/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EventRecoveryExecution } from './EventRecoveryExecution.js';
import type { ReleaseEventRoutingRetryBatchHandlerReplay } from './ReleaseEventRoutingRetryBatchHandlerReplay.js';
import type { ReleaseEventRoutingRetryBatchHandlerRequest } from './ReleaseEventRoutingRetryBatchHandlerRequest.js';
/**
 * Routing and subscriber outcome for the exact attempt queued by this batch. Present for queued retries.
 */
export type ReleaseEventRoutingRetryBatchDelivery = {
  /**
   * Exact routing generation started by the batch.
   */
  routing_generation?: string;
  status: 'routing_pending' | 'routing_terminal' | 'handler_pending' | 'handler_terminal' | 'unknown';
  routing_state?: 'pending' | 'processing' | 'failed' | 'filtered' | 'cancelled' | 'enqueued';
  /**
   * Failure code recorded for the routing attempt in this batch generation.
   */
  routing_reason?: string;
  execution?: EventRecoveryExecution;
  /**
   * Present for an eligible retained handler failure when the caller has deploy access to both apps.
   */
  handler_retry?: ReleaseEventRoutingRetryBatchHandlerRequest;
  handler_replay?: ReleaseEventRoutingRetryBatchHandlerReplay;
};

