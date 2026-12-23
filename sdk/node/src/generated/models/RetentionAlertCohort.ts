/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Retention alert cohort.
 */
export type RetentionAlertCohort = {
  /**
   * Inclusive UTC entry start.
   */
  from: string;
  /**
   * Exclusive UTC entry end.
   */
  until: string;
  eligible: number;
  returned: number;
  rate: number;
};

