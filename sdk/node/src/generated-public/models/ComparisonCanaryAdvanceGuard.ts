/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Exact reviewed candidate step, traffic split and intended next stage of an accepted balanced comparison.
 */
export type ComparisonCanaryAdvanceGuard = {
  comparison_id: string;
  promotion_attempt_id: string;
  step: number;
  traffic_percent: number;
  predecessor_deployment_id: string;
  next_traffic_percent: number;
  reason: string;
};

