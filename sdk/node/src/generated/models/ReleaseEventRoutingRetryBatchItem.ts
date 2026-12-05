/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRoutingRetryBatchDelivery } from './ReleaseEventRoutingRetryBatchDelivery.js';
/**
 * One position in a routing retry batch with its original event and observed outcomes.
 */
export type ReleaseEventRoutingRetryBatchItem = {
  job_id: string;
  acceptance_id: string;
  generation: string;
  accepted_at: string;
  /**
   * Present when the submitted acceptance matched a retained item of this incident.
   */
  event_source?: string;
  event_id?: string;
  item_url?: string;
  state: 'pending' | 'waiting' | 'queued' | 'stopped';
  reason?: 'receipt_expired' | 'route_changed' | 'authorization_changed' | 'attempt_changed';
  /**
   * True when operator cancellation stopped this retry.
   */
  cancelled_by_operator?: boolean;
  delivery?: ReleaseEventRoutingRetryBatchDelivery;
};

