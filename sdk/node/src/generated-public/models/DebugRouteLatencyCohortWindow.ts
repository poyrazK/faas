/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Request count and available p95 for one startup group and window.
 */
export type DebugRouteLatencyCohortWindow = {
  request_count: number;
  /**
   * Count-weighted p95. Present when the group contains at least 100 observed requests in this window.
   */
  p95_ms?: number;
};

