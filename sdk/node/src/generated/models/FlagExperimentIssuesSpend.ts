/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Issue events of the variant's customers after first exposure, from the environment's deployments.
 */
export type FlagExperimentIssuesSpend = {
  customers_with_issues: number;
  events: number;
  /**
   * Each issue counted once per customer and UTC day.
   */
  issue_days: number;
  events_per_customer: number;
  change_vs_control?: number;
};

