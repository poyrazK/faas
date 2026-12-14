/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PromotionServingVerification } from './PromotionServingVerification.js';
export type FirstGitProductionActivation = {
  production_url: string;
  visibility?: 'internal' | 'public';
  traffic_percent: number;
  review_token?: string;
  review_expires_at?: string;
  accepted_at?: string;
  proof?: PromotionServingVerification;
};

