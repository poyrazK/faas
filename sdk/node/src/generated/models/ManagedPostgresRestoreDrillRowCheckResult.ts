/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Recorded verdict of a named row check.
 */
export type ManagedPostgresRestoreDrillRowCheckResult = {
  name: string;
  status: 'pending' | 'passed' | 'failed' | 'error' | 'not_run';
  /**
   * Stable outcome code for this check.
   */
  code: string;
};

