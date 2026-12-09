/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { BackupScheduleFirstRunWebhookRef } from './BackupScheduleFirstRunWebhookRef.js';
/**
 * The exact database and approval digest for applying a reviewed schedule.
 */
export type ApplyProjectBackupScheduleChangeRequest = {
  /**
   * Database name or UUID to apply the reviewed schedule change to.
   */
  database: string;
  /**
   * Request one email to the account or organization owner when the first backup reaches a final result.
   */
  notify_first_run?: boolean;
  first_run_webhook?: BackupScheduleFirstRunWebhookRef;
  first_run_overdue_webhook?: BackupScheduleFirstRunWebhookRef;
};

