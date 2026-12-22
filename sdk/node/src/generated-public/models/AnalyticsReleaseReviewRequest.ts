/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Analytics release review request.
 */
export type AnalyticsReleaseReviewRequest = {
  flag: string;
  config_version: number;
  report_key: string;
  /**
   * Defaults to funnel when omitted.
   */
  kind?: 'funnel' | 'retention';
};

