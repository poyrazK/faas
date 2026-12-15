/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBackupCompletionForecast } from './ProjectEnvironmentBackupCompletionForecast.js';
import type { ProjectEnvironmentBackupWorkload } from './ProjectEnvironmentBackupWorkload.js';
/**
 * The projected headroom of one environment for the reviewed start time.
 */
export type ProjectBackupScheduleImpactEnvironment = {
  environment: string;
  environment_id: string;
  workloads: Array<ProjectEnvironmentBackupWorkload>;
  policy_revision: number;
  backup_status: 'passed' | 'stale' | 'missing' | 'unverified' | 'pending' | 'cleanup_pending' | 'failed' | 'unavailable' | 'unmonitored';
  status: 'before_expiry' | 'at_risk' | 'unknown';
  reason: 'backup_policy_disabled' | 'proposed_start_at_or_after_expiry' | 'verified_backup_unavailable' | 'completion_before_expiry' | 'completion_may_miss_expiry' | 'completion_at_or_after_expiry' | 'insufficient_history' | 'history_unavailable' | 'manual_verification' | 'scheduled_start_uncertain';
  fresh_until?: string;
  start_seconds_before_expiry?: number;
  completion_seconds_before_expiry?: number;
  completion_forecast?: ProjectEnvironmentBackupCompletionForecast;
};

