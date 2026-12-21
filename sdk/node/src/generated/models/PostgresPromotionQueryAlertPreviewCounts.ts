/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Counts of matching, non-matching and inconclusive comparisons in the alert preview.
 */
export type PostgresPromotionQueryAlertPreviewCounts = {
  evaluated: number;
  comparable: number;
  insufficient_evidence: number;
  baseline_eligible: number;
  proposed_eligible: number;
  newly_eligible: number;
  no_longer_eligible: number;
};

