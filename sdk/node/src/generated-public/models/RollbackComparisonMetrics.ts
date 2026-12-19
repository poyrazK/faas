/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Request and latency metrics for one deployment in the window.
 */
export type RollbackComparisonMetrics = {
  requests: number;
  server_errors: number;
  latency_requests: number;
  /**
   * Percentage in the range 0 to 100. Absent if fewer than 20 requests were observed.
   */
  http_5xx_rate_pct?: number;
  /**
   * Estimated p95 in milliseconds. Absent if fewer than 100 eligible latency samples or the percentile is unavailable.
   */
  p95_latency_ms?: number;
};

