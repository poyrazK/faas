/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightStepRequest } from './InsightStepRequest.js';
/**
 * A retention query.
 */
export type InsightRetentionRequest = {
  start: InsightStepRequest;
  return: InsightStepRequest;
  from?: string;
  until?: string;
  period?: 'day' | 'week';
  periods?: number;
  unit?: 'customer' | 'subject';
  /**
   * Split cohorts by flag:KEY or property:KEY, or with unit subject profile:KEY. KEY/1 groups paths.
   */
  by?: string;
  /**
   * Restrict account retention to a saved cohort in this environment.
   */
  cohort_id?: string;
  /**
   * Environment live cohort key for account retention without a saved cohort or breakdown.
   */
  cohort?: string;
  /**
   * A distinct live cohort evaluated with the same events and completed-period cutoff.
   */
  comparison_cohort?: string;
};

