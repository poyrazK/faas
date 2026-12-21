/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Set which named GitHub jobs must pass before a release can be promoted.
 */
export type SetDeploymentCheckPolicyRequest = {
  expected_revision: number;
  /**
   * Required jobs in .github/workflows/FILE.yml:JOB format. An empty array clears the policy.
   */
  required_checks: Array<string>;
};

