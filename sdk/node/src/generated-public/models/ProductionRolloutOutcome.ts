/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PromotionServingVerification } from './PromotionServingVerification.js';
/**
 * The retained terminal verdict and evidence for a production rollout attempt.
 */
export type ProductionRolloutOutcome = {
  status: 'verified' | 'failed' | 'aborted';
  /**
   * Candidate from the recorded rollout.
   */
  deployment_id: string;
  predecessor_deployment_id: string;
  promotion_attempt_id: string;
  comparison_id: string;
  /**
   * True for a rollout started from a saved preview route comparison.
   */
  saved_preview?: boolean;
  /**
   * Authenticated source link when retained.
   */
  preview_comparison_url?: string;
  /**
   * When the production rollout finished or aborted.
   */
  finished_at: string;
  /**
   * Original GET path.
   */
  path: string;
  /**
   * Dashboard path for the recorded candidate.
   */
  release_path: string;
  verification?: PromotionServingVerification;
  candidate_failure?: PromotionServingVerification;
  /**
   * A guarded rollback may be reviewed while the failed candidate still serves production.
   */
  rollback_available?: boolean;
};

