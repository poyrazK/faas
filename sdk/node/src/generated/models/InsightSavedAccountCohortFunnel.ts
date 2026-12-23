/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightStepRequest } from './InsightStepRequest.js';
/**
 * Funnel used to capture a saved cohort. Steps are empty for follow-up cohorts.
 */
export type InsightSavedAccountCohortFunnel = {
  steps: Array<InsightStepRequest>;
  from?: string;
  until?: string;
  /**
   * Go duration from the first step to the last, 1h to 720h; default 168h (in InsightSavedAccountCohortFunnel).
   */
  window?: string;
  unit?: 'customer' | 'subject';
  /**
   * flag:KEY or property:KEY (in InsightSavedAccountCohortFunnel).
   */
  by?: string;
  /**
   * Live cohort key for an account funnel without a breakdown (in InsightSavedAccountCohortFunnel).
   */
  cohort?: string;
  /**
   * A second live cohort evaluated with the same settings as cohort (in InsightSavedAccountCohortFunnel).
   */
  comparison_cohort?: string;
};

