/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Checks a saved insight against a fixed threshold or compares completed periods for funnel conversion or retention.
 */
export type SavedInsightAlert = {
  comparison: 'gt' | 'gte' | 'lt' | 'lte' | 'previous_period_drop' | 'retention_period_drop';
  /**
   * Event-ratio, funnel and retention values are fractions. Drop thresholds are positive fractions at most 1, for example 0.05 for a five percentage point drop.
   */
  threshold: number;
  /**
   * Required for drop alerts. Minimum entrants per funnel window or eligible units per retention cohort.
   */
  min_entrants?: number;
  /**
   * Optional entry event property for segment comparisons captured by funnel and retention drop alerts.
   */
  segment_property?: string;
};

