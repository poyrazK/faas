/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Recorded comparison rollout outcome with the exact production GET when available.
 */
export type RolloutOutcomeWebhookPayload = {
  /**
   * Stable outcome ID shared by retries and recipients.
   */
  event_id: string;
  app_id: string;
  app: string;
  status: 'verified' | 'failed' | 'aborted';
  promotion_attempt_id: string;
  deployment_id: string;
  predecessor_deployment_id: string;
  comparison_id: string;
  finished_at: string;
  path: string;
  /**
   * Authenticated rollout history path associated with the delivered outcome.
   */
  history_path: string;
  verification?: {
    observed_deployment_id: string;
    http_status: number;
    checked_at: string;
  };
};

