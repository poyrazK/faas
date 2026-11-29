/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type ExecutionPathHistoryCohort = {
  path: 'warm' | 'snapshot_restore' | 'fresh_boot' | 'unknown';
  requests: number;
  /**
   * Estimated 95th-percentile latency. Omitted when the histogram is empty.
   */
  p95_ms?: number;
  over_budget_min: number;
  over_budget_max: number;
};

