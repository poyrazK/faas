/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RequestExecutionTiming } from './RequestExecutionTiming.js';
/**
 * Requests in a window that took one execution path.
 */
export type RequestExecutionCohort = {
  path: 'warm' | 'snapshot_restore' | 'fresh_boot' | 'unknown';
  requests: number;
  over_budget: number;
  p95_ms: number;
  /**
   * Per-request admission wait p95. Present for observed wake cohorts.
   */
  p95_wake_wait_ms?: number;
  observed_wakes: number;
  example_wake_id?: string;
  wake_wait?: RequestExecutionTiming;
  guest_execution?: RequestExecutionTiming;
};

