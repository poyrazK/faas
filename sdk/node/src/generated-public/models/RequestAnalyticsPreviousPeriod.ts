/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Totals of the window of the same length just before the analytics window (compare=previous). Past the minute tier's horizon its edges widen to whole hours, so it can be up to an hour longer.
 */
export type RequestAnalyticsPreviousPeriod = {
  /**
   * Inclusive start of the previous window.
   */
  from: string;
  /**
   * Exclusive end of the previous window; the analytics window starts here or within the hour before.
   */
  until: string;
  requests: number;
  error_requests: number;
  error_rate_pct: number;
  cold_boots: number;
  p50_ms: number;
  p95_ms: number;
  p99_ms: number;
  /**
   * With a country or consumer filter: requests of the previous window whose country or consumer was not kept; its counts can be short by up to this many. Absent when none.
   */
  unlisted_requests?: number;
};

