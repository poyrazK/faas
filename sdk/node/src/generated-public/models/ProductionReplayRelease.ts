/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ComparisonRepairRollout } from './ComparisonRepairRollout.js';
import type { PreviewProductionHandoff } from './PreviewProductionHandoff.js';
import type { ProductionRepairVerificationTarget } from './ProductionRepairVerificationTarget.js';
import type { PromotionServingVerification } from './PromotionServingVerification.js';
import type { RollbackOperation } from './RollbackOperation.js';
/**
 * The deployment and source revision linked to a replay repair.
 */
export type ProductionReplayRelease = {
  status: string;
  /**
   * Original GET checked on the staged and production release.
   */
  path: string;
  target: ProductionRepairVerificationTarget;
  handoff: PreviewProductionHandoff;
  deployment_id?: string;
  promotion_attempt_id?: string;
  verification?: PromotionServingVerification;
  rollout?: ComparisonRepairRollout;
  /**
   * Exact predecessor recorded by the failed comparison repair promotion.
   */
  rollback_target_deployment_id?: string;
  /**
   * The failed comparison repair still serves all traffic and has no accepted rollback. Review the rollback before applying.
   */
  rollback_available?: boolean;
  rollback?: RollbackOperation;
};

