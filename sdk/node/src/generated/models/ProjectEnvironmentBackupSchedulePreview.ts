/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBackupCompletionForecast } from './ProjectEnvironmentBackupCompletionForecast.js';
import type { ProjectEnvironmentBackupWorkload } from './ProjectEnvironmentBackupWorkload.js';
/**
 * The completion estimate for a proposed backup start in one environment.
 */
export type ProjectEnvironmentBackupSchedulePreview = {
  project: string;
  project_id: string;
  environment: string;
  environment_id: string;
  database_id: string;
  database_name: string;
  workloads: Array<ProjectEnvironmentBackupWorkload>;
  policy_revision: number;
  evaluated_at: string;
  backup_status: 'passed' | 'stale' | 'missing' | 'unverified' | 'pending' | 'cleanup_pending' | 'failed' | 'unavailable';
  daily_at_utc: string;
  current_next_run_at: string;
  proposed_next_run_at: string;
  verify_after_delivery: boolean;
  forecast_basis: 'current_schedule_history';
  /**
   * Deadline for the current verified archive
   */
  fresh_until?: string;
  /**
   * Signed time between the proposed start and the deadline. Zero places the start at expiry.
   */
  start_seconds_before_expiry?: number;
  /**
   * Signed time between the latest estimated completion and the deadline. Negative values indicate a possible shortfall.
   */
  completion_seconds_before_expiry?: number;
  completion_forecast?: ProjectEnvironmentBackupCompletionForecast;
};

