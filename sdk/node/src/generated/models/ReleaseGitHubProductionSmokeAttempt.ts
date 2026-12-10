/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The outcome of a single GitHub workflow attempt against a production release.
 */
export type ReleaseGitHubProductionSmokeAttempt = {
  status: 'running' | 'passed' | 'failed';
  run_id: string;
  run_attempt: number;
  job_id: string;
  job_url: string;
  updated_at: string;
};

