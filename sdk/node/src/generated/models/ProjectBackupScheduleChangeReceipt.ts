/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { BackupScheduleFirstRunWebhookRef } from './BackupScheduleFirstRunWebhookRef.js';
/**
 * The result of applying a reviewed schedule change to its pinned database.
 */
export type ProjectBackupScheduleChangeReceipt = {
  plan_id: string;
  project_id: string;
  database_id: string;
  database: string;
  status: 'applied';
  applied_at: string;
  daily_at_utc: string;
  next_run_at: string;
  /**
   * First-run email was requested when applying this plan.
   */
  notify_first_run?: boolean;
  first_run_webhook?: BackupScheduleFirstRunWebhookRef;
  first_run_overdue_webhook?: BackupScheduleFirstRunWebhookRef;
};

