/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Select the production request and releases to replay and compare.
 */
export type ProductionReplayComparisonRequest = {
  /**
   * Last passing deployment for the recorded GET.
   */
  baseline_deployment_id: string;
  /**
   * Retained deployment with the missing or changed production check.
   */
  deployment_id: string;
  /**
   * Common synthetic JSON fixture for both isolated runtimes.
   */
  fixture: Record<string, any>;
};

