/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresBackupRefreshPlan } from './ManagedPostgresBackupRefreshPlan.js';
import type { ProjectEnvironmentBackupFollowUp } from './ProjectEnvironmentBackupFollowUp.js';
import type { ProjectEnvironmentBackupRefreshStatus } from './ProjectEnvironmentBackupRefreshStatus.js';
import type { ProjectPromotionRecoveryBinding } from './ProjectPromotionRecoveryBinding.js';
/**
 * One reviewed database target and the bindings that associate it with the environment.
 */
export type ProjectEnvironmentBackupBatchDatabase = {
  database_id: string;
  action: 'refresh' | 'ready' | 'in_progress' | 'needs_attention';
  /**
   * Reason for the selected action. For an at-risk refresh this is schedule_at_expiry or schedule_after_expiry.
   */
  code: string;
  /**
   * Expiry of the current evidence for a selected at-risk refresh.
   */
  fresh_until?: string;
  bindings: Array<ProjectPromotionRecoveryBinding>;
  plan?: ManagedPostgresBackupRefreshPlan;
  refresh?: ProjectEnvironmentBackupRefreshStatus;
  follow_up?: ProjectEnvironmentBackupFollowUp;
};

