/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRoutingRetryBatchCancellation } from './ReleaseEventRoutingRetryBatchCancellation.js';
/**
 * The identity and aggregate progress of a saved routing retry batch.
 */
export type ReleaseEventRoutingRetryBatchSummary = {
  batch_id: string;
  created_at: string;
  item_count: number;
  pending_count: number;
  waiting_count: number;
  queued_count: number;
  /**
   * Includes items cancelled by an operator.
   */
  stopped_count: number;
  cancellation?: ReleaseEventRoutingRetryBatchCancellation;
};

