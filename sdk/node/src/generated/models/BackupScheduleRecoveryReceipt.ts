/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { BackupScheduleFirstRunWebhookDelivery } from './BackupScheduleFirstRunWebhookDelivery.js';
/**
 * The linked recovery refresh and optional webhook delivery evidence.
 */
export type BackupScheduleRecoveryReceipt = {
  status: 'not_started' | 'in_progress' | 'verified' | 'failed';
  operation_id?: string;
  refresh_state?: 'delivering' | 'awaiting_verification' | 'verifying' | 'passed' | 'failed';
  started_at?: string;
  finished_at?: string;
  archive_id?: string;
  verification_run_id?: string;
  error_code?: string;
  /**
   * Completion webhook delivery for the linked recovery when a receiver was selected.
   */
  webhook_delivery?: BackupScheduleFirstRunWebhookDelivery;
};

