/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PromotionServingVerifications } from './PromotionServingVerifications.js';
/**
 * Immutable acceptance of a guarded traffic promotion or comparison canary start with optional timestamped serving verification.
 */
export type DeploymentPromotionReceipt = {
  attempt_id: string;
  request_hash: string;
  app_id: string;
  deployment_id: string;
  /**
   * Original serving guard; empty requires no serving sibling.
   */
  expected_serving_deployment_id: string;
  scope: string;
  project_id?: string;
  environment_id?: string;
  accepted_at: string;
  /**
   * The app policy authorized this promotion.
   */
  automatic?: boolean;
  serving_verification?: PromotionServingVerifications;
};

