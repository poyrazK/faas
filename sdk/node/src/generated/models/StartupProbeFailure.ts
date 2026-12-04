/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A non-2xx HTTP response observed by the deployment's startup probe. This is not a post-start readiness or liveness result.
 */
export type StartupProbeFailure = {
  method: 'GET';
  path: string;
  http_status: number;
};

