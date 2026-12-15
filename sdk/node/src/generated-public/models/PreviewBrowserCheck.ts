/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewBrowserRequestFailure } from './PreviewBrowserRequestFailure.js';
import type { PreviewBrowserWorkload } from './PreviewBrowserWorkload.js';
/**
 * Browser verification tied to the selected release or PR workload set and GitHub Actions run.
 */
export type PreviewBrowserCheck = {
  id?: string;
  repository?: string;
  spec?: string;
  /**
   * SHA-256 of the committed Playwright spec.
   */
  spec_sha256?: string;
  commit_sha: string;
  deployment_id: string;
  workloads?: Array<PreviewBrowserWorkload>;
  outcome: 'running' | 'passed' | 'failed';
  observed_deployment_id?: string;
  observed_workloads?: Array<string>;
  workflow_run_id: string;
  run_attempt?: number;
  first_failure?: string;
  failed_request?: PreviewBrowserRequestFailure;
  updated_at: string;
};

