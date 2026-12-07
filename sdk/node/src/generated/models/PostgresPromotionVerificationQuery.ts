/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresQueryComparisonMetrics } from './PostgresQueryComparisonMetrics.js';
export type PostgresPromotionVerificationQuery = {
  query_id: string;
  before: PostgresQueryComparisonMetrics;
  after: PostgresQueryComparisonMetrics;
  latency_increase_percent: number;
  added_execution_ms_per_minute: number;
};

