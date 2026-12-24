/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Confirms a release start plan.
 */
export type StartProjectReleaseRequest = {
  plan_hash: string;
  /**
   * Replace the production values the plan lists as replaced.
   */
  replace_production_values?: boolean;
};

