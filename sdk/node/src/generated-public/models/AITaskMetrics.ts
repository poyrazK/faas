/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Counts and cost measured for one study arm.
 */
export type AITaskMetrics = {
  tasks: number;
  completed: number;
  failed: number;
  missing: number;
  pending: number;
  quality_passed: number;
  gateway_calls: number;
  provider_attempts: number;
  failed_calls: number;
  without_calls: number;
  uncertain_spend_tasks: number;
  off_route_tasks: number;
  ai_spend_millicents: number;
  ai_millicents_per_completion: number | null;
  completion_percent: number;
  outcome_coverage_percent: number;
  quality_percent: number | null;
  p50_completion_ms: number | null;
  p95_completion_ms: number | null;
};

