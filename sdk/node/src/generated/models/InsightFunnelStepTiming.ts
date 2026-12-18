/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Elapsed time from the preceding matched step among units that completed both steps.
 */
export type InsightFunnelStepTiming = {
  samples: number;
  /**
   * Median elapsed time in milliseconds.
   */
  p50_ms: number;
  /**
   * Nearest-rank 90th percentile in milliseconds.
   */
  p90_ms: number;
};

