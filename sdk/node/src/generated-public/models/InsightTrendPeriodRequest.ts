/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A trend over the most recent complete UTC buckets and the equally long window immediately before them.
 */
export type InsightTrendPeriodRequest = {
  event: string;
  /**
   * Exact string matches on event properties. Every key must match on each compared series.
   */
  where?: Record<string, string>;
  comparison_event?: string;
  cohort?: string;
  interval?: 'day' | 'week';
  /**
   * Requested lookback for each window.
   */
  range_days: number;
};

