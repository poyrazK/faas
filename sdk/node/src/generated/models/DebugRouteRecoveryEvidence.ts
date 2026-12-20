/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DebugRouteLatencySample } from './DebugRouteLatencySample.js';
import type { DebugRouteLatencyStartupSamples } from './DebugRouteLatencyStartupSamples.js';
import type { DebugRouteLatencyStartupWindow } from './DebugRouteLatencyStartupWindow.js';
import type { DebugRouteLatencyWindow } from './DebugRouteLatencyWindow.js';
import type { DebugRouteRecoveryExample } from './DebugRouteRecoveryExample.js';
import type { DebugRouteRolloutComparison } from './DebugRouteRolloutComparison.js';
import type { DebugRouteRuntimeEvent } from './DebugRouteRuntimeEvent.js';
import type { DebugRouteSelector } from './DebugRouteSelector.js';
import type { DebugRouteStartupGroup } from './DebugRouteStartupGroup.js';
import type { DebugRouteSuccessfulSample } from './DebugRouteSuccessfulSample.js';
/**
 * Request counts and retained evidence for one route and window.
 */
export type DebugRouteRecoveryEvidence = {
  app_id: string;
  scope: string;
  project_id?: string;
  environment_id?: string;
  route: DebugRouteSelector;
  window_start: string;
  window_end: string;
  serving_deployment_ids: Array<string>;
  coverage: 'observed_only' | 'unavailable';
  /**
   * Stable explanation when coverage is unavailable.
   */
  reason?: string;
  request_count: number;
  server_errors: number;
  example?: DebugRouteRecoveryExample;
  failure_samples?: Array<DebugRouteRecoveryExample>;
  rollout_comparison?: DebugRouteRolloutComparison;
  successful_sample?: DebugRouteSuccessfulSample;
  /**
   * Matching terminal events, newest first. Omitted when unavailable or incomplete.
   */
  runtime_events?: Array<DebugRouteRuntimeEvent>;
  /**
   * True when runtime events were requested but could not be read. An omitted runtime_events list then does not mean no events.
   */
  runtime_events_unavailable?: boolean;
  latency?: DebugRouteLatencyWindow;
  latency_sample?: DebugRouteLatencySample;
  startup_breakdown?: DebugRouteLatencyStartupWindow;
  startup_samples?: DebugRouteLatencyStartupSamples;
  /**
   * Selected startup group when the window has verified coverage.
   */
  startup_group?: DebugRouteStartupGroup;
  /**
   * An individual retained request from the selected group closest to its weighted p95, when available.
   */
  startup_comparison_sample?: DebugRouteLatencySample;
};

