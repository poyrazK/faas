/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Select a PR preview or staged production release from its GitHub deployment status. Omit outcome to start the check.
 */
export type PreviewBrowserCheckRequest = {
  deployment_id: string;
  github_deployment_id: number;
  check_id?: string;
  /**
   * Select the required browser check for the whole PR preview.
   */
  environment?: boolean;
  /**
   * Pull request number for a PR preview.
   */
  pr_number?: number;
  /**
   * Required Playwright spec of a PR preview environment or staged production release.
   */
  spec?: string;
  /**
   * SHA-256 digest of the Playwright spec used for this browser run.
   */
  spec_sha256?: string;
  outcome?: 'passed' | 'failed';
  observed_deployment_id?: string;
  observed_workloads?: Array<string>;
  first_failure?: string;
};

