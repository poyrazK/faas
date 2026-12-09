/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { GitHubPushFailedJob } from './GitHubPushFailedJob.js';
/**
 * Available job evidence from the selected failed GitHub Actions attempt.
 */
export type GitHubPushRunFailure = {
  jobs: Array<GitHubPushFailedJob>;
  /**
   * Additional jobs may be available on GitHub.
   */
  truncated?: boolean;
};

