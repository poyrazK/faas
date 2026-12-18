/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The last 30 UTC days. Percentages are left out when enough_calls is false (under 20 calls a day).
 */
export type MCPListingStatusSpan = {
  days: number;
  enough_calls: boolean;
  availability_percent?: number;
  error_percent?: number;
  p50_ms?: number;
  p95_ms?: number;
  /**
   * hours in a readiness maintenance window, left out of availability
   */
  maintenance_hours?: number;
};

