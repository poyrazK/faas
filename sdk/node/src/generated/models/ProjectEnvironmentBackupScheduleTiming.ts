/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBackupCompletionForecast } from './ProjectEnvironmentBackupCompletionForecast.js';
import type { ProjectEnvironmentBackupFollowUp } from './ProjectEnvironmentBackupFollowUp.js';
/**
 * The schedule's projected position relative to the current verification deadline.
 */
export type ProjectEnvironmentBackupScheduleTiming = {
  code: 'refresh_in_progress' | 'schedule_missing' | 'schedule_after_expiry' | 'schedule_at_expiry' | 'manual_verification' | 'schedule_before_expiry';
  fresh_until?: string;
  next_run_at?: string;
  seconds_before_expiry?: number;
  verify_after_delivery?: boolean;
  active_refresh_id?: string;
  completion_forecast?: ProjectEnvironmentBackupCompletionForecast;
  follow_up?: ProjectEnvironmentBackupFollowUp;
};

