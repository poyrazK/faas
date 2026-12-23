/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRestoreDrillRowCheckResult } from './ManagedPostgresRestoreDrillRowCheckResult.js';
/**
 * Recorded progress and outcome of one restore drill.
 */
export type ManagedPostgresRestoreDrillRun = {
  run_id: string;
  source_database_id: string;
  point_in_time: string;
  /**
   * The table the read-only check was asked to read.
   */
  expect_table?: string;
  status: 'running' | 'passed' | 'failed';
  step: 'restore' | 'check' | 'cleanup' | 'complete';
  /**
   * Stable outcome code once the check has passed or the run has failed.
   */
  code?: string;
  created_at: string;
  /**
   * Deadline for restoring and checking the copy. Cleanup can continue afterward.
   */
  expires_at: string;
  /**
   * When the SQL check succeeded.
   */
  checked_at?: string;
  /**
   * When cleanup was confirmed.
   */
  cleaned_at?: string;
  /**
   * Elapsed time from admission to a successful SQL check.
   */
  time_to_check_ms?: number;
  /**
   * On history lists, true when the run used the current source data identity.
   */
  matches_current_source?: boolean;
  /**
   * Named verdicts in request order.
   */
  check_results?: Array<ManagedPostgresRestoreDrillRowCheckResult>;
  /**
   * Schedule revision that admitted this run.
   */
  schedule_revision?: string;
};

