/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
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

