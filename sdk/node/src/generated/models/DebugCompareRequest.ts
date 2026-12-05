/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DebugCompareBeforeAfterRequest } from './DebugCompareBeforeAfterRequest.js';
import type { DebugCompareRolloutStageRequest } from './DebugCompareRolloutStageRequest.js';
import type { DebugCompareSavedWindows } from './DebugCompareSavedWindows.js';
/**
 * POST body for /v1/apps/{slug}/debug/compare.
 */
export type DebugCompareRequest = {
  /**
   * Source deployment id.
   */
  source: string;
  /**
   * Mirror deployment id.
   */
  mirror: string;
  /**
   * Optional exact-match route filter.
   */
  route?: string | null;
  /**
   * Lookback duration (e.g. '24h'). Defaults to 1h for a shared window or 30m per side with before_after.
   */
  since?: string | null;
  /**
   * Window end (RFC3339). Defaults to the settled telemetry cutoff for a shared window.
   */
  until?: string | null;
  before_after?: DebugCompareBeforeAfterRequest;
  rollout_stage?: DebugCompareRolloutStageRequest;
  windows?: DebugCompareSavedWindows;
  /**
   * Include the slow-request trace breakdown for one exact route. Requires route and a comparison window.
   */
  trace_breakdown?: boolean;
};

