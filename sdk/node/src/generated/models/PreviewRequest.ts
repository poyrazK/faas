/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * An authenticated request for an exact verified preview route.
 */
export type PreviewRequest = {
  /**
   * Production parent app slug when supplied.
   */
  parent_app?: string;
  commit_sha: string;
  deployment_id: string;
  /**
   * Verified app-relative GET path without query parameters.
   */
  path: string;
};

