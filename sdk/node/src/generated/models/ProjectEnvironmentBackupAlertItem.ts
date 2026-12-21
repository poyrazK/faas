/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBackupAlertAction } from './ProjectEnvironmentBackupAlertAction.js';
import type { ProjectEnvironmentBackupAlertForecast } from './ProjectEnvironmentBackupAlertForecast.js';
import type { ProjectEnvironmentBackupWorkload } from './ProjectEnvironmentBackupWorkload.js';
/**
 * An environment alert with affected workloads and suggested follow-up.
 */
export type ProjectEnvironmentBackupAlertItem = {
  project: string;
  project_id: string;
  environment: string;
  environment_id: string;
  status: 'warning' | 'expired';
  /**
   * Earliest backup freshness deadline in the alert.
   */
  fresh_until: string;
  evaluated_at: string;
  workloads: Array<ProjectEnvironmentBackupWorkload>;
  follow_up: ProjectEnvironmentBackupAlertAction;
  /**
   * Scheduled completion forecasts for passing backups in the warning window.
   */
  completion_forecasts?: Array<ProjectEnvironmentBackupAlertForecast>;
  /**
   * Exact backup check when the primary follow-up is a batch preview.
   */
  backup_check_follow_up?: ProjectEnvironmentBackupAlertAction;
};

