/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBackupCoverageAction } from './ProjectEnvironmentBackupCoverageAction.js';
import type { ProjectEnvironmentBackupWorkload } from './ProjectEnvironmentBackupWorkload.js';
/**
 * Backup coverage and the affected workloads for one environment.
 */
export type ProjectEnvironmentBackupCoverageItem = {
  project: string;
  project_id: string;
  environment: string;
  environment_id: string;
  policy_revision: number;
  status: 'healthy' | 'warning' | 'expired' | 'blocked' | 'not_applicable' | 'unmonitored' | 'overdue' | 'unknown';
  /**
   * Stable reason code for the row's status.
   */
  reason: string;
  last_attempted_at?: string;
  /**
   * Last completed evidence read for this policy and warning window.
   */
  last_successful_check_at?: string;
  next_check_at?: string;
  /**
   * Earliest known freshness deadline in the checked evidence.
   */
  fresh_until?: string;
  workloads: Array<ProjectEnvironmentBackupWorkload>;
  follow_up: ProjectEnvironmentBackupCoverageAction;
};

