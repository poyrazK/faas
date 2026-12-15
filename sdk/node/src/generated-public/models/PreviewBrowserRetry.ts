/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewBrowserJob } from './PreviewBrowserJob.js';
import type { PreviewBrowserWorkload } from './PreviewBrowserWorkload.js';
/**
 * Expiring retry review with a durable receipt after submission.
 */
export type PreviewBrowserRetry = {
  plan_id: string;
  preview: string;
  parent_app: string;
  repository: string;
  workflow: string;
  commit_sha: string;
  job: PreviewBrowserJob;
  workloads: Array<PreviewBrowserWorkload>;
  /**
   * One of planned, accepted, outcome_unknown, attempt_observed, or rejected.
   */
  status: string;
  expires_at: string;
  next_attempt: number;
  /**
   * GitHub URL for the next attempt after it has been observed.
   */
  attempt_url?: string;
};

