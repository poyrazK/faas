/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresPromotionVerificationQuery } from './PostgresPromotionVerificationQuery.js';
/**
 * A reason and any threshold that contributed to the release verification verdict.
 */
export type PostgresPromotionVerificationExplanation = {
  scope: 'database_wide';
  before_coverage_percent: number;
  after_coverage_percent: number;
  /**
   * Number of queries in the saved comparison that met both thresholds.
   */
  matching_query_count: number;
  largest_added_execution_ms_per_minute?: number;
  /**
   * Highest added execution time per minute first. Every row met both thresholds.
   */
  queries: Array<PostgresPromotionVerificationQuery>;
};

