/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts } from './ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts.js';
/**
 * Final counts for the selected handler retries and their linked replays, sent to matching publisher app webhooks.
 */
export type ReleaseEventRoutingHandlerRetrySelectionFinishedWebhookPayload = {
  /**
   * Stable selection completion identifier shared by recipients and delivery retries.
   */
  event_id: string;
  batch_id: string;
  selection_id: string;
  incident_id: string;
  deployment_id: string;
  /**
   * When Gregale observed the selection and its linked replays had settled.
   */
  finished_at: string;
  counts: ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts;
  /**
   * Authenticated relative API URL for the saved selection.
   */
  results_url: string;
  /**
   * Relative release dashboard URL for this exact saved selection.
   */
  dashboard_url?: string;
};

