/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Health criteria fixed at the start of a coordinated rollback. Omit the policy to use the defaults.
 */
export type DatabaseSwitchHealthPolicy = {
  /**
   * Total verification window in seconds. Defaults to 120.
   */
  timeout_seconds: number;
  /**
   * Minimum elapsed time between the first and last passing rounds. Defaults to 30.
   */
  stabilize_seconds: number;
  /**
   * Minimum number of consecutive successful rounds. Defaults to 3.
   */
  consecutive_successes: number;
};

