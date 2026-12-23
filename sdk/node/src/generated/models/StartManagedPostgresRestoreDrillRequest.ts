/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRestoreDrillRowCheck } from './ManagedPostgresRestoreDrillRowCheck.js';
/**
 * Point-in-time restore and bounded SQL check of a temporary copy.
 */
export type StartManagedPostgresRestoreDrillRequest = {
  /**
   * Caller-supplied ID to reuse when retrying.
   */
  run_id: string;
  /**
   * Point inside the source database's restore window.
   */
  point_in_time: string;
  /**
   * Optional unquoted schema.table name to check on the copy.
   */
  expect_table?: string;
  checks?: Array<ManagedPostgresRestoreDrillRowCheck>;
};

