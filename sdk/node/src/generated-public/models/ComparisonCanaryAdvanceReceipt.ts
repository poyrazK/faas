/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Committed advancement of one reviewed comparison stage. The current production traffic and final GET proof are read separately.
 */
export type ComparisonCanaryAdvanceReceipt = {
  comparison_id: string;
  promotion_attempt_id: string;
  step: number;
  traffic_percent: number;
  predecessor_deployment_id: string;
  next_traffic_percent: number;
  reason: string;
  app_id: string;
  deployment_id: string;
  audit_id: string;
  committed_at: string;
};

