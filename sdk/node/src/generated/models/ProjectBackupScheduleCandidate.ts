/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A proposed UTC start and its estimated effect on the selected environments.
 */
export type ProjectBackupScheduleCandidate = {
  daily_at_utc: string;
  proposed_next_run_at: string;
  status: 'fits' | 'below_minimum_headroom' | 'at_risk' | 'unknown';
  limiting_environment_id?: string;
  minimum_completion_seconds_before_expiry?: number;
};

