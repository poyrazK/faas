/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBackupCompletionForecast } from './ProjectEnvironmentBackupCompletionForecast.js';
/**
 * A completion estimate for a specific database delivery shown with an alert.
 */
export type ProjectEnvironmentBackupAlertForecast = {
  database_id: string;
  database_name: string;
  fresh_until: string;
  next_run_at: string;
  verify_after_delivery: boolean;
  forecast: ProjectEnvironmentBackupCompletionForecast;
};

