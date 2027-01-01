/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A retained 2xx request paired with a 5xx from the same release.
 */
export type DebugRouteSuccessfulSample = {
  failure_request_id: string;
  request_id: string;
  deployment_id: string;
  status: number;
  received_at: string;
};

