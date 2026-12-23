/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Follow-up commands after changing a schedule with replacement checks.
 */
export type ManagedPostgresRestoreDrillScheduleVerification = {
  /**
   * Runs the revision created by the update.
   */
  run_now_command_args: Array<string>;
  /**
   * Replace the MAX_AGE placeholder with the freshness limit.
   */
  strict_check_command_args_template: Array<string>;
  /**
   * Checks the revision created by the update. Replace the MAX_AGE placeholder with the freshness limit.
   */
  pinned_check_command_args_template?: Array<string>;
};

