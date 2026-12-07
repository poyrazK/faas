/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DeploymentCheckPolicyEvidence } from './DeploymentCheckPolicyEvidence.js';
import type { GitHubReleaseCheckEvidence } from './GitHubReleaseCheckEvidence.js';
/**
 * Saved checks and candidate data for a zero-traffic staged deployment.
 */
export type ReleaseStagingEvidence = {
  path: string;
  status: string;
  http_status?: number;
  browser_status?: string;
  first_failure?: string;
  browser_run_url?: string;
  github_check?: GitHubReleaseCheckEvidence;
  check_policy?: DeploymentCheckPolicyEvidence;
};

