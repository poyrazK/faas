/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A recorded setup, workload deployment, or application response failure.
 */
export type PreviewEnvironmentFailure = {
  stage: string;
  workload?: string;
  parent_app?: string;
  deployment_id?: string;
  /**
   * Commit deployed by the failing workload.
   */
  commit_sha?: string;
  /**
   * Dashboard link to the exact deployment and its logs.
   */
  logs_url?: string;
};

