/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { BackupScheduleFirstRunWebhookRef } from './BackupScheduleFirstRunWebhookRef.js';
/**
 * The recovery review digest and optional receiver for the exact retry.
 */
export type StartProjectBackupScheduleRecoveryRequest = {
  /**
   * Digest from the reviewed recovery preview.
   */
  plan_digest: string;
  /**
   * Enabled same-project receiver subscribed to postgres.backup.schedule_recovery.finished. Saved at admission.
   */
  recovery_webhook?: BackupScheduleFirstRunWebhookRef;
};

