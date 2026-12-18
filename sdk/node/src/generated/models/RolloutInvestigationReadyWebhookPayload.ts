/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A saved-preview canary investigation finished collecting evidence.
 */
export type RolloutInvestigationReadyWebhookPayload = {
  /**
   * Stable investigation event ID shared by retries and recipients.
   */
  event_id: string;
  investigation_id: string;
  app_id: string;
  app: string;
  status: 'complete' | 'partial';
  promotion_attempt_id: string;
  deployment_id: string;
  predecessor_deployment_id: string;
  candidate_http_status: number;
  completed_at: string;
  /**
   * Signed-in rollout history path for this attempt.
   */
  history_path: string;
  restoration?: {
    observed_deployment_id: string;
    http_status: number;
    checked_at: string;
  };
  repair_lookup?: {
    tool: 'gregale_get_promotion_repair';
    arguments: {
      app: string;
      promotion_attempt_id: string;
    };
  };
};

