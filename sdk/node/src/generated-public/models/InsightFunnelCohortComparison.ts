/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightFunnelStep } from './InsightFunnelStep.js';
import type { InsightTrendCohort } from './InsightTrendCohort.js';
/**
 * Funnel steps for the second live cohort.
 */
export type InsightFunnelCohortComparison = {
  cohort: InsightTrendCohort;
  steps: Array<InsightFunnelStep>;
  /**
   * The query or second live cohort reached its account limit.
   */
  truncated: boolean;
};

