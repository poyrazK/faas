/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DebugRouteRolloutWindow } from './DebugRouteRolloutWindow.js';
/**
 * Recorded rollout boundaries and available route telemetry for the adjacent full windows.
 */
export type DebugRouteRolloutComparison = {
  /**
   * Stable reason a comparison window is unavailable.
   */
  reason?: string;
  started_at?: string;
  completed_at?: string;
  deployment_id?: string;
  before?: DebugRouteRolloutWindow;
  after?: DebugRouteRolloutWindow;
};

