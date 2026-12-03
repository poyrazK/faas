/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEfficiencyWindow } from './ReleaseEfficiencyWindow.js';
/**
 * Compute and request efficiency before and after a release.
 */
export type ReleaseEfficiencyResponse = {
  status: 'available' | 'sole_production_required' | 'rollout_window_unavailable' | 'no_previous_release' | 'outside_retention' | 'settling' | 'incomplete_telemetry' | 'sample_limited' | 'mixed_traffic' | 'insufficient_traffic' | 'traffic_changed' | 'mixed_workload' | 'metering_incomplete';
  deployment_id: string;
  minimum_successes: number;
  baseline?: ReleaseEfficiencyWindow;
  current?: ReleaseEfficiencyWindow;
  /**
   * Relative change in metered compute per 1,000 successful HTTP origin requests.
   */
  compute_change_percent?: number;
};

