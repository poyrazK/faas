/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Exact preview release identity and bounded application response text.
 */
export type PreviewRequestResult = {
  root_slug: string;
  commit_sha: string;
  deployment_id: string;
  path: string;
  http_status: number;
  /**
   * Untrusted application response text.
   */
  body: string;
  body_truncated: boolean;
};

