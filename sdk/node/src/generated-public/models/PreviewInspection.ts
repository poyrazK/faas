/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Select a serving PR preview workload by PR number or exact deployment UUID.
 */
export type PreviewInspection = {
  /**
   * Pull request number to resolve or require.
   */
  pr_number?: number;
  /**
   * Exact preview deployment UUID.
   */
  deployment_id?: string;
  /**
   * Recorded workload name. Defaults to the root workload.
   */
  workload?: string;
  /**
   * Optional app UUIDs that restrict both the preview root and selected workload.
   */
  allowed_workload_app_ids?: Array<string>;
  method?: 'GET' | 'HEAD';
  /**
   * Capture request diagnostics for this preview response.
   */
  trace?: boolean;
  /**
   * App-relative request path with an optional query.
   */
  path: string;
};

