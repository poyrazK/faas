/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Recommended next step for a study or rollout, with reasons.
 */
export type AITaskRecommendation = {
  action: 'keep_control' | 'suggest_candidate';
  reasons: Array<string>;
  estimated_savings_millicents_per_completion: number | null;
  lower_95_millicents: number | null;
  upper_95_millicents: number | null;
};

