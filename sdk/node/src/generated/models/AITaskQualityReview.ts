/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AITaskQualityProjection } from './AITaskQualityProjection.js';
/**
 * Observation only. Manual promotion always uses the original recommendation.
 */
export type AITaskQualityReview = (AITaskQualityProjection & {
  pass_gap_lower_95_pp: number | null;
  pass_gap_upper_95_pp: number | null;
  savings_millicents_per_pass: number | null;
  lower_95_millicents: number | null;
  upper_95_millicents: number | null;
  action: 'suggest_candidate' | 'keep_control' | 'inconclusive';
  reasons: Array<string>;
  disagrees: boolean;
});

