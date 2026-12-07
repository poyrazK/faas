/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PromotionServingVerification } from './PromotionServingVerification.js';
export type ComparisonCanaryVerification = {
  status: 'pending' | 'verified' | 'failed';
  candidate?: PromotionServingVerification;
  predecessor?: PromotionServingVerification;
  restoration?: PromotionServingVerification;
};

