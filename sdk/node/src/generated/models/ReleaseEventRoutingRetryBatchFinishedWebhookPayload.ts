/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRoutingRetryBatchOutcomeCounts } from './ReleaseEventRoutingRetryBatchOutcomeCounts.js';
/**
 * Final outcomes for a retry batch, sent to matching publisher app webhooks once the batch settles.
 */
export type ReleaseEventRoutingRetryBatchFinishedWebhookPayload = {
  /**
   * Stable notification identifier shared by recipients and delivery retries.
   */
  event_id: string;
  batch_id: string;
  incident_id: string;
  deployment_id: string;
  /**
   * When Gregale observed the batch had settled.
   */
  finished_at: string;
  counts: ReleaseEventRoutingRetryBatchOutcomeCounts;
  /**
   * Authenticated relative API URL for the saved batch results.
   */
  results_url: string;
};

