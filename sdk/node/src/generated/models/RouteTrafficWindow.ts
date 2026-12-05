/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Half-open comparison window with independent coverage. The request count, error rate and p95 are omitted if the full window is unavailable.
 */
export type RouteTrafficWindow = {
  from: string;
  until: string;
  telemetry_complete?: boolean;
  telemetry_gaps?: Array<string>;
  requests?: number;
  error_rate_pct?: number;
  p95_ms?: number;
};

