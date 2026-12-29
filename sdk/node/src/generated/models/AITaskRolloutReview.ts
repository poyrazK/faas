/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AITaskFallbackReview } from './AITaskFallbackReview.js';
import type { AITaskQualityReview } from './AITaskQualityReview.js';
import type { AITaskReport } from './AITaskReport.js';
import type { AITaskRollout } from './AITaskRollout.js';
/**
 * A rollout's measured results and recommendation.
 */
export type AITaskRolloutReview = {
  rollout: AITaskRollout;
  quality_cost?: AITaskQualityReview;
  fallback_analysis?: AITaskFallbackReview;
  report: AITaskReport;
  matures_at: string;
  eligible_tasks: number;
  open_calls: number;
  control_fallback_percent: number;
  candidate_fallback_percent: number;
  /**
   * Measured control tasks that lost a call when a gateway stopped unexpectedly. Up to 2% of each arm is left out of the report; above that they stay in it and block a promotion with incomplete_spend.
   */
  control_lost_tasks?: number;
  /**
   * The same count for the candidate.
   */
  candidate_lost_tasks?: number;
  targets: Array<{
    arm: string;
    integration_id: string;
    model: string;
    position: number;
    calls: number;
    failures: number;
    ai_spend_millicents: number;
  }>;
};

