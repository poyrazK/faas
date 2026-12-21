/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRestoreDrillRowCheck } from './ManagedPostgresRestoreDrillRowCheck.js';
/**
 * The requested restore drill cadence and checks to run on each copy.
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
  /**
   * Return a conflict if a schedule already exists.
   */
  create_only?: boolean;
  /**
   * Named row checks for each drill. Omit to configure a schedule without row checks.
   */
  checks?: Array<ManagedPostgresRestoreDrillRowCheck>;
};

