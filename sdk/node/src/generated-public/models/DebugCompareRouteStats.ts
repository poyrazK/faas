/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Per-route latency, 5xx counts, and slow-request counts for represented requests on both sides of the comparison.
 */
export type DebugCompareRouteStats = {
  route: string;
  source_p50_ms?: number | null;
  source_p95_ms?: number | null;
  source_p99_ms?: number | null;
  source_count?: number | null;
  /**
   * Represented 5xx responses. Omitted when this side has no error evidence.
   */
  source_server_errors?: number;
  /**
   * Represented source requests meeting the recorded latency cutoff. Omitted when this side has no samples.
   */
  source_slow_requests?: number;
  mirror_p50_ms?: number | null;
  mirror_p95_ms?: number | null;
  mirror_p99_ms?: number | null;
  mirror_count?: number | null;
  /**
   * Represented 5xx responses on the mirror deployment. Omitted when the mirror has no error evidence.
   */
  mirror_server_errors?: number;
  /**
   * Represented mirror requests meeting the recorded latency cutoff. Omitted when this side has no samples.
   */
  mirror_slow_requests?: number;
};

