/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Insight event accounts request.
 */
export type InsightEventAccountsRequest = {
  event: string;
  /**
   * Inclusive effective bucket start.
   */
  from: string;
  /**
   * Exclusive effective bucket end.
   */
  until: string;
  /**
   * Exact event properties to match. An empty string matches an explicitly empty property value.
   */
  where?: Record<string, string>;
  /**
   * Cursor from the previous page (in InsightEventAccountsRequest).
   */
  after?: string;
  /**
   * Live cohort key from the series.
   */
  cohort?: string;
  /**
   * Series membership refresh timestamp required for an exact drill-down across a cohort refresh.
   */
  cohort_refreshed_at?: string;
};

