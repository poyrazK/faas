/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The requested restore drill cadence and optional table to check on each copy.
 */
export type SetManagedPostgresRestoreDrillScheduleRequest = {
  /**
   * Fixed cadence in seconds. The first slot is due one cadence after enabling or changing the schedule.
   */
  every_seconds: number;
  /**
   * Optional unquoted schema.table to verify in the private restore copy.
   */
  expect_table?: string;
};

