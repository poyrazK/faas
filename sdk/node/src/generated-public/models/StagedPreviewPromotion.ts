/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Preview comparison evidence that a staged promotion must match.
 */
export type StagedPreviewPromotion = {
  comparison_url: string;
  /**
   * Passing staged route check from the saved comparison.
   */
  check_id: string;
  /**
   * Start the existing balanced rollout at 1% traffic.
   */
  rollout?: 'balanced';
  /**
   * Confirm the original app-relative GET path without a query.
   */
  path: string;
};

