/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EventRecoveryExecution } from './EventRecoveryExecution.js';
import type { ReleaseEventRoutingDeferredRetry } from './ReleaseEventRoutingDeferredRetry.js';
import type { ReleaseEventRoutingRecoveryRetryRequest } from './ReleaseEventRoutingRecoveryRetryRequest.js';
/**
 * Routing and handler progress for one delivery approved during incident recovery.
 */
export type ReleaseEventRoutingRecoveryStatusItem = {
  job_id: string;
  event_source: string;
  event_id: string;
  accepted_at: string;
  /**
   * Whether the exact original acceptance is still retained.
   */
  receipt_available: boolean;
  /**
   * Relative URL for inspecting the approved receipt in its backfill job.
   */
  item_url: string;
  /**
   * Unknown means the item was enqueued and its handler outcome cannot be verified with retained evidence.
   */
  status: 'routing_pending' | 'routing_retryable' | 'routing_terminal' | 'handler_pending' | 'handler_terminal' | 'unknown';
  /**
   * Current backfill item routing state.
   */
  routing_state: string;
  routing_attempts: number;
  /**
   * Recorded routing failure code when available.
   */
  routing_reason?: string;
  execution?: EventRecoveryExecution;
  /**
   * Details for retrying the observed failed attempt. Present for an eligible item when the incident route is restored and the caller has deploy access to both apps.
   */
  retry?: ReleaseEventRoutingRecoveryRetryRequest;
  deferred_retry?: ReleaseEventRoutingDeferredRetry;
  /**
   * An active retry batch for the current routing attempt.
   */
  retry_batch_id?: string;
};

