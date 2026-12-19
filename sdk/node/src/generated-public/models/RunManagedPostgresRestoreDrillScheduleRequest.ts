/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Request for one immediate run of the active restore drill schedule.
 */
export type RunManagedPostgresRestoreDrillScheduleRequest = {
  /**
   * Stable request ID for retrying the same start.
   */
  request_id: string;
  /**
   * Active schedule revision required for a new run.
   */
  schedule_revision?: string;
};

