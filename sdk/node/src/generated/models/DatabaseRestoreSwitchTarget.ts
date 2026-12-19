/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Identities from the saved rehearsal-backed review. Requires expected_plan_hash and rehearsal_run_id on the switch request.
 */
export type DatabaseRestoreSwitchTarget = {
  app_id: string;
  /**
   * Serving deployment recorded in the rehearsal.
   */
  deployment_id: string;
  /**
   * Required with environment_id for a named environment.
   */
  project_id?: string;
  /**
   * Required with project_id for a named environment.
   */
  environment_id?: string;
};

