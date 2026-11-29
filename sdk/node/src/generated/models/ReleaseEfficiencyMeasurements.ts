/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Compute and request measurements for one window.
 */
export type ReleaseEfficiencyMeasurements = {
  /**
   * Metered MB-seconds divided by 1024 and normalized to 1,000 successes.
   */
  compute_gb_seconds_per_1000_successes: number;
  /**
   * Distinct request-triggered cold boots and snapshot restores per 1,000 requests. Omitted if request execution labels are incomplete.
   */
  wakes_per_1000_requests?: number;
  p95_ms: number;
  server_error_rate_percent: number;
};

