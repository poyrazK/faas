/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * An original event receipt with evidence relevant to release recovery.
 */
export type ReleaseEventRecoveryReceipt = {
  event_source: string;
  event_id: string;
  accepted_at: string;
  receipt_url: string;
  /**
   * Original pre-enqueue routing failure confirmed by an incident recovery preview.
   */
  routing_failure_code?: string;
  /**
   * When the original pre-enqueue routing attempt failed.
   */
  routing_failed_at?: string;
};

