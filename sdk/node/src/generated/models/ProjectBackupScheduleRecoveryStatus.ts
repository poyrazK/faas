/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { BackupSchedulePromotionCheck } from './BackupSchedulePromotionCheck.js';
import type { BackupSchedulePromotionRecheck } from './BackupSchedulePromotionRecheck.js';
import type { BackupScheduleRecoveryReceipt } from './BackupScheduleRecoveryReceipt.js';
import type { ProjectBackupScheduleHistoryCheck } from './ProjectBackupScheduleHistoryCheck.js';
import type { ProjectBackupScheduleHistoryEnvironment } from './ProjectBackupScheduleHistoryEnvironment.js';
/**
 * The tracked recovery attempt and a fresh check of its promotion evidence.
 */
export type ProjectBackupScheduleRecoveryStatus = {
  plan_id: string;
  project: string;
  project_id: string;
  database: string;
  database_id: string;
  scope: 'project_protected_environments' | 'selected_protected_environments';
  reviewed_environment_ids?: Array<string>;
  environments: Array<ProjectBackupScheduleHistoryEnvironment>;
  /**
   * Backup schedule revision recorded in this recovery status.
   */
  schedule_revision?: string;
  first_run_status: string;
  first_run_error_code?: string;
  first_run: ProjectBackupScheduleHistoryCheck;
  recovery: BackupScheduleRecoveryReceipt;
  promotion_checks: Array<BackupSchedulePromotionCheck>;
  /**
   * Current backup gate evidence when check_promotion=true.
   */
  promotion_recheck?: BackupSchedulePromotionRecheck;
};

