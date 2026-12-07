/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The saved cache plan and readiness attempt to use when promoting a production candidate.
 */
export type PreparedCachePromotionRequest = {
  /**
   * Caller-generated attempt ID for reading gateway readiness while promotion is in progress.
   */
  cache_attempt_id?: string;
  /**
   * Version of the saved cache plan chosen for promotion.
   */
  cache_plan_version: string;
  expected_serving_deployment_id?: string;
  max_verification_age?: string;
  allow_unsupported?: boolean;
  require_application_ack?: boolean;
};

