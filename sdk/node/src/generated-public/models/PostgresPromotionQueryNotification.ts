/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Decision or delivery status for the opted-in promotion regression webhook.
 */
export type PostgresPromotionQueryNotification = {
  /**
   * Stable ID shared by all attempts to deliver the event.
   */
  event_id?: string;
  /**
   * Delivery in the destination app webhook ledger.
   */
  delivery_id?: string;
  status: 'not_triggered' | 'pending' | 'skipped' | 'queued' | 'retrying' | 'delivered' | 'failed' | 'delivery_unavailable';
  code: string;
};

