/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DebugRouteLatencySample } from './DebugRouteLatencySample.js';
import type { DebugRouteLatencyStartupBreakdown } from './DebugRouteLatencyStartupBreakdown.js';
import type { DebugRouteLatencyWindow } from './DebugRouteLatencyWindow.js';
import type { DebugRouteSelector } from './DebugRouteSelector.js';
/**
 * The baseline and current latency observations for one route.
 */
export type DebugRouteLatencyFinding = {
  route: DebugRouteSelector;
  baseline_basis: 'preceding_window' | 'before_rollout';
  baseline: DebugRouteLatencyWindow;
  current: DebugRouteLatencyWindow;
  sample?: DebugRouteLatencySample;
  faster_sample?: DebugRouteLatencySample;
  baseline_sample?: DebugRouteLatencySample;
  cold_start_sample?: DebugRouteLatencySample;
  startup_breakdown?: DebugRouteLatencyStartupBreakdown;
};

