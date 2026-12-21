/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The first failed GET observed under the browser grant. Present with preview diagnostic access.
 */
export type PreviewBrowserRequestFailure = {
  workload: string;
  workload_app: string;
  deployment_id: string;
  http_status: number;
  lookup: {
    url: string;
    request_id: string;
  };
  diagnostics_url?: string;
};

