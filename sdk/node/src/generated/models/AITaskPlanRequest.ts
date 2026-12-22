/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AITaskRolloutConfig } from './AITaskRolloutConfig.js';
/**
 * Request to plan a task rollout without starting it.
 */
export type AITaskPlanRequest = {
  config: AITaskRolloutConfig;
  eligible_per_day: number;
  expected_completion_percent: number;
  quality_failures: number;
  /**
   * Optional control misses for projections with max_pass_loss_pp.
   */
  control_quality_failures?: number;
  control_millicents?: number;
  candidate_millicents?: number;
  history_id?: string;
};

