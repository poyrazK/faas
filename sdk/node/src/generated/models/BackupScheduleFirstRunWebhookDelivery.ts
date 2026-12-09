/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Delivery progress for a first-run webhook selected when the reviewed schedule was applied.
 */
export type BackupScheduleFirstRunWebhookDelivery = {
  app_id: string;
  webhook_id: string;
  /**
   * Stable identifier assigned when the signed delivery is queued.
   */
  delivery_id?: string;
  status: 'waiting' | 'queued' | 'pending' | 'in_flight' | 'succeeded' | 'failed' | 'dead' | 'skipped' | 'unavailable';
  attempt: number;
  delivered_at?: string;
};

