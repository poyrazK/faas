/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RequestExecutionCohort } from './RequestExecutionCohort.js';
/**
 * How an app's requests were served (warm, restored or booted) in a window.
 */
export type RequestExecutionPathsResponse = {
  /**
   * Echoes the explicit minute subset when supplied.
   */
  matched_minutes?: Array<string>;
  from: string;
  until: string;
  /**
   * Echoes the deployment filter when supplied.
   */
  deployment_id?: string;
  window_clamped: boolean;
  budget_ms: number;
  truncated: boolean;
  cohorts: Array<RequestExecutionCohort>;
  telemetry_complete?: boolean;
  telemetry_gaps?: Array<string>;
};

