/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The newest release announced.
 */
export type ReleaseNotesDeliveryLast = {
  deployment_id: string;
  revision?: number;
  state: 'waiting' | 'sent' | 'skipped';
  sent_at?: string;
  /**
   * Absent when no channel was told.
   */
  channel_state?: 'pending' | 'delivered' | 'failed';
  channel_error?: string;
};

