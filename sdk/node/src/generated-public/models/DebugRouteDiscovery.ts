/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DebugRouteFinding } from './DebugRouteFinding.js';
import type { DebugRouteLatencyFinding } from './DebugRouteLatencyFinding.js';
import type { DebugRouteStartupGroup } from './DebugRouteStartupGroup.js';
/**
 * Ranked route findings and attribution status for a closed window.
 */
export type DebugRouteDiscovery = {
  app_id: string;
  scope: string;
  project_id?: string;
  environment_id?: string;
  window_start: string;
  window_end: string;
  serving_deployment_ids: Array<string>;
  coverage: 'observed_only' | 'unavailable';
  /**
   * Stable explanation when coverage or attributed traffic is unavailable.
   */
  reason?: string;
  /**
   * Some observed request traffic lacks an exact route label.
   */
  attribution_incomplete: boolean;
  findings: Array<DebugRouteFinding>;
  /**
   * More routes had findings than fit in this response.
   */
  truncated: boolean;
  latency?: DebugRouteLatencyFinding;
  startup_group?: DebugRouteStartupGroup;
};

