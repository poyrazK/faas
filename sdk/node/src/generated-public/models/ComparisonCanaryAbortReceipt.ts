/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Committed exact abort and predecessor restoration. Current production traffic and the original GET are reported separately.
 */
export type ComparisonCanaryAbortReceipt = {
  comparison_id: string;
  promotion_attempt_id: string;
  step: number;
  traffic_percent: number;
  app_id: string;
  deployment_id: string;
  predecessor_deployment_id: string;
  reason?: string;
  audit_id: string;
  committed_at: string;
  restored_traffic_percent: number;
};

