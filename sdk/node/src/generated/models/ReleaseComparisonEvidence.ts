/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ComparisonRepairRollout } from './ComparisonRepairRollout.js';
import type { PromotionServingVerification } from './PromotionServingVerification.js';
/**
 * Exact release and GET evidence for a comparison repair or saved preview rollout.
 */
export type ReleaseComparisonEvidence = {
  comparison_id: string;
  /**
   * True when the comparison ID identifies a staged preview check.
   */
  saved_preview?: boolean;
  /**
   * Authenticated source link when retained.
   */
  preview_comparison_url?: string;
  path: string;
  status: string;
  message: string;
  rollout?: ComparisonRepairRollout;
  verification?: PromotionServingVerification;
};

