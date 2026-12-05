/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Saved terminal routing or handler outcome for one approved backfill item on a watched receipt.
 */
export type ReleaseEventRoutingRecoveryFinishedWebhookPayload = {
  watch_id: string;
  incident_id: string;
  deployment_id: string;
  job_id: string;
  event_source: string;
  /**
   * The original receipt’s event identifier.
   */
  event_id: string;
  accepted_at: string;
  /**
   * Phase that recorded the terminal result. Present on newly generated notices.
   */
  stage?: 'routing' | 'handler';
  outcome: 'succeeded' | 'failed' | 'dead_lettered' | 'expired' | 'cancelled' | 'superseded' | 'filtered';
  /**
   * Stable reason code for a terminal routing outcome.
   */
  routing_reason?: string;
  attempts: number;
  completed_at?: string;
  recorded_at: string;
  item_url: string;
  review_url: string;
};

