/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRestoreDrillRun } from './ManagedPostgresRestoreDrillRun.js';
/**
 * Freshness verdict for the latest attempt on the current source data identity.
 */
export type ManagedPostgresRestoreDrillCheck = {
  source_database_id: string;
  /**
   * Whether the latest attempt passed its SQL check within the age limit.
   */
  passed: boolean;
  status: 'passed' | 'missing' | 'stale' | 'pending' | 'failed' | 'unavailable';
  code: 'restore_drill_fresh' | 'restore_drill_evidence_missing' | 'restore_drill_evidence_stale' | 'restore_drill_pending' | 'restore_drill_failed' | 'restore_drill_evidence_unavailable';
  /**
   * Explanation of the freshness verdict.
   */
  detail: string;
  /**
   * Server time used to evaluate the check age.
   */
  evaluated_at: string;
  /**
   * Requested upper bound on the age of a successful SQL check.
   */
  max_age_seconds: number;
  /**
   * Whether this verdict requires row evidence from the current schedule.
   */
  require_scheduled_checks?: boolean;
  /**
   * Active revision with named row checks when evaluating scheduled evidence.
   */
  schedule_revision?: string;
  /**
   * Age of the successful SQL check on the latest attempt when available.
   */
  check_age_seconds?: number;
  /**
   * Age of the most recent successful check for the current source data.
   */
  last_success_age_seconds?: number;
  latest_attempt?: ManagedPostgresRestoreDrillRun;
  last_success?: ManagedPostgresRestoreDrillRun;
  /**
   * Revision-pinned CLI command for starting the current schedule when scheduled row evidence is missing.
   */
  run_now_command_args?: Array<string>;
};

