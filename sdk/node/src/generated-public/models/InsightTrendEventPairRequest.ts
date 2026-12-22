/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Two distinct events with a shared date range, UTC interval and optional live cohort.
 */
export type InsightTrendEventPairRequest = {
  /**
   * First event and numerator in ratio reports.
   */
  event: string;
  /**
   * Exact string matches on event properties. Every key must match on each compared series (in InsightTrendEventPairRequest).
   */
  where?: Record<string, string>;
  /**
   * Second event and denominator in ratio reports.
   */
  comparison_event: string;
  interval?: 'day' | 'week';
  /**
   * A single live cohort applied to both event series.
   */
  cohort?: string;
  from?: string;
  until?: string;
};

