/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Select the exact private preview deployment and HTTP path to verify.
 */
export type PreviewVerificationRequest = {
  /**
   * Full pull request head SHA.
   */
  commit_sha: string;
  /**
   * App-relative GET path.
   */
  path: string;
  /**
   * Optional expected parent app slug.
   */
  parent_app?: string;
  /**
   * Optional exact deployment UUID. A replacement for the same head returns 409.
   */
  deployment_id?: string;
};

