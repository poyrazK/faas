/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresBackupRefreshPlan } from './ManagedPostgresBackupRefreshPlan.js';
import type { ProjectBackupScheduleHistoryCheck } from './ProjectBackupScheduleHistoryCheck.js';
import type { ProjectBackupScheduleHistoryEnvironment } from './ProjectBackupScheduleHistoryEnvironment.js';
import type { ProjectBackupScheduleRecoveryApproval } from './ProjectBackupScheduleRecoveryApproval.js';
/**
 * A preview of recovering a failed first delivery against the current schedule.
 */
export type ProjectBackupScheduleRecoveryPreview = {
  plan_id: string;
  project: string;
  project_id: string;
  database: string;
  database_id: string;
  scope: 'project_protected_environments' | 'selected_protected_environments';
  reviewed_environment_ids?: Array<string>;
  environments: Array<ProjectBackupScheduleHistoryEnvironment>;
  /**
   * Schedule revision pinned by the reviewed first run.
   */
  schedule_revision?: string;
  first_run_status: string;
  first_run_error_code?: string;
  observed_at: string;
  status: 'ready' | 'blocked' | 'superseded';
  reason_code: 'refresh_ready' | 'first_run_not_retryable' | 'schedule_unavailable' | 'schedule_busy' | 'source_unavailable' | 'destination_unavailable' | 'schedule_revision_changed' | 'recovery_already_started';
  first_run: ProjectBackupScheduleHistoryCheck;
  /**
   * The one-off refresh plan for the reviewed revision when recovery is ready.
   */
  refresh_plan?: ManagedPostgresBackupRefreshPlan;
  /**
   * Explicit approval handoff when recovery is ready.
   */
  approval?: ProjectBackupScheduleRecoveryApproval;
};

