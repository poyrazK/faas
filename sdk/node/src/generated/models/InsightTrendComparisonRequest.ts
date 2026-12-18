/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type InsightTrendComparisonRequest = {
  event: string;
  /**
   * Exact string matches on event properties. Every key must match on each compared series.
   */
  where?: Record<string, string>;
  cohort: string;
  comparison_cohort: string;
  interval?: 'day' | 'week';
  from?: string;
  until?: string;
};

