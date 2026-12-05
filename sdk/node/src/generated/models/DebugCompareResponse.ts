/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DebugCompareBeforeAfter } from './DebugCompareBeforeAfter.js';
import type { DebugCompareRolloutStageResult } from './DebugCompareRolloutStageResult.js';
import type { DebugCompareRouteStats } from './DebugCompareRouteStats.js';
import type { DebugCompareTraceBreakdown } from './DebugCompareTraceBreakdown.js';
/**
 * POST response from /v1/apps/{slug}/debug/compare.
 */
export type DebugCompareResponse = {
  /**
   * App identity; present on servers supporting comparison-window metadata.
   */
  app_id?: string;
  /**
   * Effective lookback after the current retention cutoff; native default is 1h.
   */
  since?: string;
  window_start?: string;
  window_end?: string;
  /**
   * Whether the requested start was moved to the current plan-retention cutoff.
   */
  retention_clamped?: boolean;
  /**
   * Minimum represented requests per release on a route for a qualified 5xx rate change.
   */
  server_error_min_requests?: number;
  /**
   * Inclusive recorded latency cutoff in milliseconds for slow-request counts on both sides.
   */
  slow_request_threshold_ms?: number;
  /**
   * Applied exact route filter; omitted for all routes.
   */
  route_filter?: string;
  source: string;
  mirror: string;
  before_after?: DebugCompareBeforeAfter;
  rollout_stage?: DebugCompareRolloutStageResult;
  trace_breakdown?: DebugCompareTraceBreakdown;
  /**
   * Verification proof for saving this exact response to release history.
   */
  snapshot_proof?: string;
  routes: Array<DebugCompareRouteStats>;
};

