/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { BackupScheduleFirstRunFollowUp } from './BackupScheduleFirstRunFollowUp.js';
import type { BackupScheduleFirstRunNotification } from './BackupScheduleFirstRunNotification.js';
import type { BackupScheduleFirstRunWebhookDelivery } from './BackupScheduleFirstRunWebhookDelivery.js';
import type { BackupSchedulePendingDiagnostics } from './BackupSchedulePendingDiagnostics.js';
import type { BackupScheduleRecoveryNextStep } from './BackupScheduleRecoveryNextStep.js';
import type { BackupScheduleRecoveryReceipt } from './BackupScheduleRecoveryReceipt.js';
import type { ProjectBackupScheduleFirstRunEnvironment } from './ProjectBackupScheduleFirstRunEnvironment.js';
/**
 * The first scheduled delivery and verification after applying a reviewed change.
 */
export type ProjectBackupScheduleFirstRun = {
  plan_id: string;
  project: string;
  project_id: string;
  database: string;
  database_id: string;
  status: 'not_applied' | 'tracking_unavailable' | 'scheduled' | 'delivering' | 'awaiting_verification' | 'verifying' | 'met_headroom' | 'missed_headroom' | 'delivery_failed' | 'verification_failed' | 'verification_unavailable' | 'superseded';
  /**
   * Automation verdict derived from the first-run status. Present on servers with first-run gating.
   */
  headroom_gate?: 'passed' | 'pending' | 'failed' | 'unavailable';
  notification?: BackupScheduleFirstRunNotification;
  webhook_delivery?: BackupScheduleFirstRunWebhookDelivery;
  overdue_webhook_delivery?: BackupScheduleFirstRunWebhookDelivery;
  pending_diagnostics?: BackupSchedulePendingDiagnostics;
  follow_up?: BackupScheduleFirstRunFollowUp;
  /**
   * Receipt linked to the reviewed plan when available for a retryable delivery failure.
   */
  recovery?: BackupScheduleRecoveryReceipt;
  recovery_next_step?: BackupScheduleRecoveryNextStep;
  scope: 'project_protected_environments' | 'selected_protected_environments';
  /**
   * Explicit environment selectors saved with a selected-scope review.
   */
  reviewed_environment_ids?: Array<string>;
  error_code?: string;
  schedule_revision?: string;
  scheduled_at?: string;
  run_id?: string;
  started_at?: string;
  delivered_at?: string;
  verification_run_id?: string;
  completed_at?: string;
  minimum_headroom_seconds: number;
  limiting_environment_id?: string;
  minimum_actual_headroom_seconds?: number;
  environments: Array<ProjectBackupScheduleFirstRunEnvironment>;
};

