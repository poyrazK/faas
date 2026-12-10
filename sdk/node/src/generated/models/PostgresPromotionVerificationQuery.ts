/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresQueryComparisonMetrics } from './PostgresQueryComparisonMetrics.js';
/**
 * A changed query fingerprint that contributed to the promotion verification.
 */
export type PostgresPromotionVerificationQuery = {
  query_id: string;
  before: PostgresQueryComparisonMetrics;
  after: PostgresQueryComparisonMetrics;
  latency_increase_percent: number;
  added_execution_ms_per_minute: number;
};

