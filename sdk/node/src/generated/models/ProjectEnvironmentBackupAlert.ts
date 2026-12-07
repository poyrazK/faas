/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBackupAlertDatabase } from './ProjectEnvironmentBackupAlertDatabase.js';
import type { ProjectEnvironmentBackupFollowUp } from './ProjectEnvironmentBackupFollowUp.js';
/**
 * The current policy or timing concern for an environment's portable backups.
 */
export type ProjectEnvironmentBackupAlert = {
  status: 'warning' | 'expired';
  code: 'environment_backup_expiring' | 'environment_backup_expired';
  policy_revision: number;
  warn_before_seconds: number;
  databases: Array<ProjectEnvironmentBackupAlertDatabase>;
  follow_up?: ProjectEnvironmentBackupFollowUp;
};

