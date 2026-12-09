/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Email delivery status for the reviewed schedule's first backup result.
 */
export type BackupScheduleFirstRunNotification = {
  /**
   * Email is waiting for the backup result, queued for delivery, accepted by the mail provider, failed after retries, or skipped because there is no eligible owner.
   */
  status: 'waiting' | 'queued' | 'sent' | 'failed' | 'skipped';
  /**
   * Recorded acceptance time for a sent email.
   */
  sent_at?: string;
};

