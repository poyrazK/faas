/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PromotionServingVerification } from './PromotionServingVerification.js';
/**
 * The verification associated with a reviewed comparison canary stage.
 */
export type ComparisonCanaryVerification = {
  status: 'pending' | 'verified' | 'failed';
  candidate?: PromotionServingVerification;
  predecessor?: PromotionServingVerification;
  restoration?: PromotionServingVerification;
};

