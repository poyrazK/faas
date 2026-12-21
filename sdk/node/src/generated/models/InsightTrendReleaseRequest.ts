/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Insight trend release request.
 */
export type InsightTrendReleaseRequest = {
  /**
   * ID of the recorded project release activation.
   */
  activation: string;
  event: string;
  comparison_event?: string;
  cohort?: string;
  comparison_cohort?: string;
  /**
   * Exact matches applied to both windows and all series.
   */
  where?: Record<string, string>;
};

