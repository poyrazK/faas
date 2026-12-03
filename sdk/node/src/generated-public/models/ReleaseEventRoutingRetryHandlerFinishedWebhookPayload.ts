/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRoutingRetryBatchHandlerReplay } from './ReleaseEventRoutingRetryBatchHandlerReplay.js';
import type { ReleaseEventRoutingRetryHandlerFinishedItem } from './ReleaseEventRoutingRetryHandlerFinishedItem.js';
/**
 * Saved outcomes for the original subscriber invocation and its completed replay, sent to matching publisher app webhooks.
 */
export type ReleaseEventRoutingRetryHandlerFinishedWebhookPayload = {
  /**
   * Stable completion identifier shared by recipients and delivery retries.
   */
  event_id: string;
  batch_id: string;
  incident_id: string;
  deployment_id: string;
  /**
   * When Gregale recorded the replay’s terminal outcome.
   */
  finished_at: string;
  item: ReleaseEventRoutingRetryHandlerFinishedItem;
  original: ReleaseEventRoutingRetryBatchHandlerReplay;
  replay: ReleaseEventRoutingRetryBatchHandlerReplay;
  /**
   * Authenticated relative URL for the batch that contains this completed handler replay.
   */
  results_url: string;
};

