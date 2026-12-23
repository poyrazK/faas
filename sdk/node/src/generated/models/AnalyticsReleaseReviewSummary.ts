/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Analytics release review summary.
 */
export type AnalyticsReleaseReviewSummary = {
  id: string;
  flag: string;
  config_version: number;
  report_name: string;
  created_at: string;
  /**
   * Older funnel reviews may omit the kind.
   */
  kind?: 'funnel' | 'retention' | 'funnel_release_comparison';
  /**
   * Release ID for a saved deployment comparison.
   */
  release_id?: string;
};

