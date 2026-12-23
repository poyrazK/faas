/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Display settings for a saved account trend with UTC calendar buckets.
 */
export type InsightTrendSettings = {
  /**
   * Total events, unique accounts, percentage of current cohort members by bucket, or the first event count divided by the second by bucket.
   */
  metric: 'events' | 'units' | 'cohort_percent' | 'event_ratio';
  property?: string;
  /**
   * Literal values to plot for the property.
   */
  values?: Array<string>;
  /**
   * Live cohort key in the report environment.
   */
  cohort?: string;
  /**
   * A distinct live cohort to compare using units or cohort_percent.
   */
  comparison_cohort?: string;
  /**
   * A second event to chart or use as the denominator of an event ratio.
   */
  comparison_event?: string;
  /**
   * Compare the two last equal windows of complete UTC buckets for one population.
   */
  compare_previous_period?: boolean;
};

