/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The app, workload, deployment and request identifiers used to retrieve retained preview diagnostics.
 */
export type PreviewRequestLookup = {
  /**
   * Production parent app slug.
   */
  app: string;
  /**
   * Production workload app slug.
   */
  workload_app: string;
  /**
   * Deployment UUID recorded on the retained preview request.
   */
  deployment_id: string;
  request_id: string;
};

