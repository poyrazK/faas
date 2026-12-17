/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Selectors and approval for enabling or following production pushes from the first connected repository.
 */
export type FirstGitTrackingRequest = {
  operation_id: string;
  review_token?: string;
  commit_sha?: string;
  deployment_id?: string;
};

