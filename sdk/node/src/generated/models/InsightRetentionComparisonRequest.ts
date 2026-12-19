/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightRetentionRequest } from './InsightRetentionRequest.js';
/**
 * Insight retention comparison request.
 */
export type InsightRetentionComparisonRequest = {
  /**
   * Account retention settings with cohort_id set to the primary saved cohort.
   */
  retention: InsightRetentionRequest;
  /**
   * A different saved account cohort in the same environment.
   */
  baseline_cohort_id: string;
};

