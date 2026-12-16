/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Calls, errors, availability and latency over one span of time.
 */
export type MCPServerStatusWindow = {
  start: string;
  end: string;
  calls: number;
  /**
   * calls minus refusals
   */
  counted: number;
  /**
   * 5xx the server returned
   */
  app_errors: number;
  /**
   * calls that failed before the server began to answer
   */
  platform_errors: number;
  /**
   * calls the gateway refused (auth, limits, spend caps)
   */
  refusals: number;
  enough_calls: boolean;
  availability_percent: number;
  error_percent: number;
  p50_ms: number;
  p95_ms: number;
  latency_max_ms: number;
  /**
   * Hours overlapping a readiness maintenance window; their calls are left out of availability.
   */
  maintenance_hours?: number;
};

