/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The customers a customer stage serves. A verified customer who matches any list is included.
 */
export type CanaryAudience = {
  /**
   * Platform customer IDs. A deploy request may also use `ref:EXTERNAL_REF`; the stored audience holds the ID.
   */
  customers?: Array<string>;
  /**
   * Names of the account's customer plans.
   */
  plans?: Array<string>;
  /**
   * Cohort keys of the project's production environment.
   */
  cohorts?: Array<string>;
};

