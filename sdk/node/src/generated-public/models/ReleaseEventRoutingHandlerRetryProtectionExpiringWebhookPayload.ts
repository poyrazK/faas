/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Advance warning for pending or waiting follow-up retry items that still hold receipts.
 */
export type ReleaseEventRoutingHandlerRetryProtectionExpiringWebhookPayload = {
  /**
   * Stable warning identifier shared by recipients and delivery retries.
   */
  event_id: string;
  batch_id: string;
  selection_id: string;
  incident_id: string;
  /**
   * Publisher deployment for the routing incident.
   */
  deployment_id: string;
  /**
   * Subscriber deployment reviewed for the follow-up.
   */
  target_deployment_id: string;
  /**
   * When Gregale observed that protection was within one hour of expiry.
   */
  observed_at: string;
  receipt_protection_until: string;
  /**
   * Items that still held receipts when the warning was queued.
   */
  protected_item_count: number;
  /**
   * Authenticated relative URL for the selection whose receipt protection is expiring.
   */
  results_url: string;
  /**
   * Relative release dashboard URL for this selection with the Protected and waiting filter enabled.
   */
  dashboard_url: string;
};

