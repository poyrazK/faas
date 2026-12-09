/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Observed retained occurrences, verified distinct customers, and unattributed events from the previous 24 hours.
 */
export type IssueImpactSummary = {
  identified_customers: number;
  /**
   * Distinct end users of verified customers, by JWT sub digest, from audited requests and exact trace samples; a lower bound (ADR-20261209093623).
   */
  identified_users?: number;
  observed_events: number;
  unattributed_events: number;
  /**
   * Legacy HTTP records with unknown folded weights; observed event counts are lower bounds.
   */
  unknown_http_batches?: number;
};

