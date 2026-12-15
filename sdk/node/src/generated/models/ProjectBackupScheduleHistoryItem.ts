/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { BackupScheduleFirstRunFollowUp } from './BackupScheduleFirstRunFollowUp.js';
import type { BackupSchedulePendingDiagnostics } from './BackupSchedulePendingDiagnostics.js';
import type { BackupScheduleRecoveryNextStep } from './BackupScheduleRecoveryNextStep.js';
import type { BackupScheduleRecoveryReceipt } from './BackupScheduleRecoveryReceipt.js';
import type { ProjectBackupScheduleHistoryCheck } from './ProjectBackupScheduleHistoryCheck.js';
import type { ProjectBackupScheduleHistoryEnvironment } from './ProjectBackupScheduleHistoryEnvironment.js';
/**
 * A historical schedule change with the evidence for its first planned delivery.
 */
export type ProjectBackupScheduleHistoryItem = {
  plan_id: string;
  database: string;
  database_id: string;
  previous_daily_at_utc: string;
  daily_at_utc: string;
  applied_at: string;
  schedule_revision?: string;
  /**
   * Current state of the saved schedule revision. Unknown means the applied plan has no matching revision record.
   */
  revision_status: 'active' | 'replaced' | 'disabled' | 'unknown';
  first_run_status: 'tracking_unavailable' | 'scheduled' | 'delivering' | 'awaiting_verification' | 'verifying' | 'met_headroom' | 'missed_headroom' | 'delivery_failed' | 'verification_failed' | 'verification_unavailable' | 'superseded';
  headroom_gate: 'passed' | 'pending' | 'failed' | 'unavailable';
  error_code?: string;
  scope: 'project_protected_environments' | 'selected_protected_environments';
  reviewed_environment_ids?: Array<string>;
  environments: Array<ProjectBackupScheduleHistoryEnvironment>;
  first_run: ProjectBackupScheduleHistoryCheck;
  /**
   * Present for a pending first run past its reviewed deadline in the project issues view.
   */
  issue_code?: 'first_run_overdue';
  /**
   * Earliest reviewed freshness expiry minus the requested minimum headroom.
   */
  deadline_at?: string;
  /**
   * Server observation time for the overdue issue.
   */
  observed_at?: string;
  /**
   * Reviewed environment whose freshness expiry sets the overdue deadline.
   */
  limiting_environment_id?: string;
  /**
   * Pinned first backup slot, included with issue diagnostics.
   */
  scheduled_at?: string;
  /**
   * Pinned verification run, when recorded and issue diagnostics are requested.
   */
  verification_run_id?: string;
  /**
   * Minimum reviewed headroom, included with issue diagnostics.
   */
  minimum_headroom_seconds?: number;
  pending_diagnostics?: BackupSchedulePendingDiagnostics;
  follow_up?: BackupScheduleFirstRunFollowUp;
  /**
   * Recovery receipt for a retryable delivery failure when diagnose is requested.
   */
  recovery?: BackupScheduleRecoveryReceipt;
  /**
   * Read recovery by reviewed plan and database.
   */
  recovery_status?: ProjectBackupScheduleHistoryCheck;
  /**
   * Preferred read-only action for a retryable failure on a diagnosed issue.
   */
  recovery_next_step?: BackupScheduleRecoveryNextStep;
};

