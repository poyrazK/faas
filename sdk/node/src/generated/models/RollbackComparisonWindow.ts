/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RollbackComparisonMetrics } from './RollbackComparisonMetrics.js';
/**
 * One settled minute shared by both deployments.
 */
export type RollbackComparisonWindow = {
  start: string;
  end: string;
  target: RollbackComparisonMetrics;
  predecessor: RollbackComparisonMetrics;
  /**
   * Observed when both sides have enough requests to compare 5xx rates.
   */
  error_status: string;
  /**
   * Observed when both sides have enough eligible latency samples to compare p95.
   */
  latency_status: string;
};

