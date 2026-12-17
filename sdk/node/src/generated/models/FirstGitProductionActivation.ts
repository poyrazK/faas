/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PromotionServingVerification } from './PromotionServingVerification.js';
/**
 * The review or retained receipt for activating the first public release.
 */
export type FirstGitProductionActivation = {
  production_url: string;
  visibility?: 'internal' | 'public';
  traffic_percent: number;
  review_token?: string;
  review_expires_at?: string;
  accepted_at?: string;
  proof?: PromotionServingVerification;
};

