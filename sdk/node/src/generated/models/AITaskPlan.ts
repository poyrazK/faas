/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AITaskQualityProjection } from './AITaskQualityProjection.js';
/**
 * Read-only rollout plan: arms, caps and expected cost.
 */
export type AITaskPlan = {
  status: 'in_reach' | 'short_sample' | 'beyond_window' | 'above_cap' | 'impossible_threshold' | 'completion_assumption';
  eligible_tasks: number;
  capped: boolean;
  assignments_per_arm: number;
  completions_per_arm: number;
  quality_minimum: number | null;
  quality_minimum_one_more: number | null;
  quality_cost?: AITaskQualityProjection;
  minimum_enrollment_minutes: number | null;
  review_after_minutes: number;
  completion_lower_percent: number | null;
  quality_lower_percent: number | null;
  control_spend_millicents: number | null;
  candidate_spend_millicents: number | null;
  simulation?: {
    trials: number;
    clear: number;
    quality_cost_clear?: number;
    control_tasks: number;
    candidate_tasks: number;
  };
};

