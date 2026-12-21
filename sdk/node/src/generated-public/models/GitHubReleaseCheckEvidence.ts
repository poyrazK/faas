/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The recorded GitHub job verdict associated with a pinned release.
 */
export type GitHubReleaseCheckEvidence = {
  workflow: string;
  job: string;
  status: 'pending' | 'failed' | 'passed' | 'unavailable';
  commit_sha: string;
  run_url?: string;
  attempt?: number;
  /**
   * The exact candidate when the job is configured for deployment-specific checks.
   */
  deployment_id?: string;
  /**
   * The provider exposed a failed job that can be reviewed for retry.
   */
  retryable?: boolean;
  /**
   * The completed GitHub job passed without a recorded grant for the exact staged deployment.
   */
  deployment_attestation_missing?: boolean;
};

