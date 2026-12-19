/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightRetentionRow } from './InsightRetentionRow.js';
import type { InsightTrendCohort } from './InsightTrendCohort.js';
/**
 * Insight retention comparison.
 */
export type InsightRetentionComparison = {
  from: string;
  until: string;
  /**
   * Shared cutoff for completed return periods.
   */
  as_of: string;
  period: 'day' | 'week';
  periods: number;
  primary: InsightRetentionRow;
  baseline: InsightRetentionRow;
  primary_cohort?: InsightTrendCohort;
  baseline_cohort?: InsightTrendCohort;
  /**
   * Either cohort or query reached its account limit.
   */
  truncated: boolean;
};

