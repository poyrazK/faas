/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A committed change from split canary traffic to a single release at 100%.
 */
export type ReleasePerformancePromotion = {
  id: string;
  scope: string;
  last_stage_id: string;
  baseline_deployment_id: string;
  target_deployment_id: string;
  promoted_at: string;
  full_traffic_ended_at?: string;
  rollout_started_at?: string;
  /**
   * Start of verified continuous 100% stable traffic before the canary.
   */
  baseline_full_started_at?: string;
};

