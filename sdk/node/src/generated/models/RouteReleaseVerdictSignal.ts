/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * For server errors the threshold and measured rates are percentages and the delta is in percentage points. Latency values are milliseconds.
 */
export type RouteReleaseVerdictSignal = {
  metric: 'server_error_rate_pct' | 'p95_ms';
  status: 'regressed' | 'within_policy' | 'unknown';
  reason: string;
  threshold: number;
  minimum_requests: number;
  baseline?: number;
  candidate?: number;
  delta?: number;
};

