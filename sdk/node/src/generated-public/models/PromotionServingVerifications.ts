/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ComparisonCanaryAbortReceipt } from './ComparisonCanaryAbortReceipt.js';
import type { ComparisonCanaryAdvanceReceipt } from './ComparisonCanaryAdvanceReceipt.js';
import type { ComparisonCanaryVerification } from './ComparisonCanaryVerification.js';
import type { PromotionServingVerification } from './PromotionServingVerification.js';
/**
 * The recorded serving checks associated with a promotion.
 */
export type PromotionServingVerifications = {
  staged_preview_check_id?: string;
  /**
   * Authenticated source link for the saved preview rollout.
   */
  staged_preview_comparison_url?: string;
  production?: PromotionServingVerification;
  predecessor?: PromotionServingVerification;
  comparison_canary?: ComparisonCanaryVerification;
  /**
   * Retained exact-route repair proofs keyed by the source promotion attempt, regression incident, or replay comparison.
   */
  repairs?: Record<string, PromotionServingVerification>;
  comparison_abort?: ComparisonCanaryAbortReceipt;
  comparison_advances?: Array<ComparisonCanaryAdvanceReceipt>;
};

