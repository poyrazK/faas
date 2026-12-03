/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type DebugRouteLatencyWindow = {
  window_start: string;
  window_end: string;
  deployment_id: string;
  request_count: number;
  /**
   * Weighted p95 in milliseconds. A zero request count indicates an empty window.
   */
  p95_ms: number;
};

