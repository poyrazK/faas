/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresBackupRefreshPlan } from './ManagedPostgresBackupRefreshPlan.js';
import type { ProjectEnvironmentBackupFollowUp } from './ProjectEnvironmentBackupFollowUp.js';
import type { ProjectEnvironmentBackupRefreshStatus } from './ProjectEnvironmentBackupRefreshStatus.js';
import type { ProjectPromotionRecoveryBinding } from './ProjectPromotionRecoveryBinding.js';
export type ProjectEnvironmentBackupBatchDatabase = {
  database_id: string;
  action: 'refresh' | 'ready' | 'in_progress' | 'needs_attention';
  code: string;
  bindings: Array<ProjectPromotionRecoveryBinding>;
  plan?: ManagedPostgresBackupRefreshPlan;
  refresh?: ProjectEnvironmentBackupRefreshStatus;
  follow_up?: ProjectEnvironmentBackupFollowUp;
};

