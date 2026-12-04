/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Weighted p95 and coverage for requests with this measured stage.
 */
export type RequestExecutionTiming = {
  p95_ms: number;
  measured_requests: number;
  /**
   * Retained request row with a measured duration nearest this stage p95.
   */
  example_request_id: string;
};

