/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectBackupScheduleImpactEnvironment } from './ProjectBackupScheduleImpactEnvironment.js';
/**
 * The current and proposed delivery timing against protected environment deadlines.
 */
export type ProjectBackupScheduleImpact = {
  project: string;
  project_id: string;
  database_id: string;
  database_name: string;
  evaluated_at: string;
  daily_at_utc: string;
  current_next_run_at: string;
  proposed_next_run_at: string;
  verify_after_delivery: boolean;
  forecast_basis: 'current_schedule_history';
  scope: 'project_protected_environments' | 'selected_protected_environments';
  /**
   * Whether every protected environment in the selected scope was successfully evaluated.
   */
  coverage_complete: boolean;
  /**
   * Number of protected environments evaluated, including those without a binding to the selected database.
   */
  evaluated_environment_count: number;
  status: 'before_expiry' | 'at_risk' | 'unknown';
  environments: Array<ProjectBackupScheduleImpactEnvironment>;
  /**
   * Environment with the smallest known completion headroom.
   */
  limiting_environment_id?: string;
  minimum_completion_seconds_before_expiry?: number;
};

