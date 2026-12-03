/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Sample counts and truncation status for slow-request trace evidence.
 */
export type DebugCompareTraceCoverage = {
  /**
   * Represented slow requests in the comparison including grouped telemetry.
   */
  retained_slow_requests: number;
  /**
   * Individually retained requests examined for trace coverage.
   */
  inspected_requests: number;
  /**
   * Distinct matching traces with a complete recorded critical path within the sample.
   */
  usable_traces: number;
  /**
   * More individually retained requests qualify than the sample limit.
   */
  sample_truncated: boolean;
};

