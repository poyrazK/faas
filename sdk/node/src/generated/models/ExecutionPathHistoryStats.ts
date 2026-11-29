/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Request counts and latency for one execution path over a window.
 */
export type ExecutionPathHistoryStats = {
  requests: number;
  /**
   * Estimated 95th-percentile latency. Omitted when the histogram is empty.
   */
  p95_ms?: number;
  over_budget_min: number;
  over_budget_max: number;
};

