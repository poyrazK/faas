/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRestoreDrillCheckChanges } from './ManagedPostgresRestoreDrillCheckChanges.js';
/**
 * Proposed configuration and exact CLI arguments for applying a partial schedule update.
 */
export type ManagedPostgresRestoreDrillScheduleUpdatePreview = {
  every_seconds: number;
  /**
   * Projected next slot if applied at preview time.
   */
  next_due_at: string;
  /**
   * Names of the row checks that would remain.
   */
  check_names: Array<string>;
  changes_revision: boolean;
  strict_evidence: 'unchanged' | 'fresh_run_required' | 'checks_required';
  /**
   * CLI arguments that apply the edit to the revision shown by the schedule.
   */
  apply_command_args: Array<string>;
  /**
   * Digest of the proposed checks and cadence against the reviewed revision.
   */
  review_digest?: string;
  check_changes?: ManagedPostgresRestoreDrillCheckChanges;
};

