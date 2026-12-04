/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ExecutionPathHistoryCohort } from './ExecutionPathHistoryCohort.js';
import type { ExecutionPathHistoryStats } from './ExecutionPathHistoryStats.js';
/**
 * Execution path breakdown for one time window.
 */
export type ExecutionPathHistoryWindow = {
  from: string;
  until: string;
  total: ExecutionPathHistoryStats;
  paths: Array<ExecutionPathHistoryCohort>;
  /**
   * Requests with execution-path evidence, including explicit unknown classifications.
   */
  path_requests: number;
  /**
   * Path request counts reconcile with the route total in every hour of the window.
   */
  path_coverage_complete: boolean;
  /**
   * Platform telemetry completeness for a comparison window, when known.
   */
  telemetry_complete?: boolean;
};

