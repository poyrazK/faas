/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type AnalyticsDashboardRetentionFollowUp = {
  report_key: string;
  alert_id: string;
  /**
   * Finalized follow-up associated with the source alert.
   */
  cohort_id: string;
  /**
   * Earlier finalized follow-up used for comparison.
   */
  baseline_cohort_id: string;
};

