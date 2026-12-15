/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBackupFollowUp } from './ProjectEnvironmentBackupFollowUp.js';
/**
 * The measured timing inputs and projected completion of the next verification.
 */
export type ProjectEnvironmentBackupCompletionForecast = {
  status: 'estimated' | 'unknown';
  reason: 'completion_before_expiry' | 'completion_may_miss_expiry' | 'completion_at_or_after_expiry' | 'insufficient_history' | 'history_unavailable' | 'manual_verification' | 'scheduled_start_uncertain';
  sample_count: number;
  earliest_completion_at?: string;
  latest_completion_at?: string;
  follow_up?: ProjectEnvironmentBackupFollowUp;
};

