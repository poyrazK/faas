/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProductionRepairVerificationTarget } from './ProductionRepairVerificationTarget.js';
/**
 * Select the production path and exact promotion attempt to verify.
 */
export type PromotionServingVerificationRequest = {
  /**
   * Check the predecessor after guarded rollback.
   */
  predecessor?: boolean;
  repair?: ProductionRepairVerificationTarget;
};

