/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresBackupCheck } from './ManagedPostgresBackupCheck.js';
import type { ProjectEnvironmentBackupRefreshStatus } from './ProjectEnvironmentBackupRefreshStatus.js';
import type { ProjectEnvironmentBackupScheduleTiming } from './ProjectEnvironmentBackupScheduleTiming.js';
import type { ProjectPromotionRecoveryBinding } from './ProjectPromotionRecoveryBinding.js';
/**
 * A bound database and the verification evidence used by its environment.
 */
export type ProjectEnvironmentBackupDatabase = {
  backup_check: ManagedPostgresBackupCheck;
  refresh_plan_available?: boolean;
  refresh?: ProjectEnvironmentBackupRefreshStatus;
  schedule_timing?: ProjectEnvironmentBackupScheduleTiming;
  delivery_error_code?: string;
  bindings: Array<ProjectPromotionRecoveryBinding>;
};

