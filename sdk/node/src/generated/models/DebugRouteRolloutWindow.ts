/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Observed route request and 5xx counts on one side of a rollout.
 */
export type DebugRouteRolloutWindow = {
  window_start: string;
  window_end: string;
  /**
   * Release associated with the observed route window when known.
   */
  deployment_id?: string;
  request_count: number;
  server_errors: number;
};

