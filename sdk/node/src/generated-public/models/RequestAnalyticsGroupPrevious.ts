/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One group's counts in the previous window (compare=previous). Absent when unknown: the group was not among the previous window's top groups and the rest were folded into __other__. A group the previous window did not see reports zero.
 */
export type RequestAnalyticsGroupPrevious = {
  requests: number;
  error_requests: number;
  error_rate_pct: number;
  p95_ms: number;
};

