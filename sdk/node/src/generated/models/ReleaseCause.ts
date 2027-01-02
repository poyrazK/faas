/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseCauseFailure } from './ReleaseCauseFailure.js';
import type { ReleaseCauseSuspect } from './ReleaseCauseSuspect.js';
/**
 * What went wrong in a release and which of its changes likely caused it.
 */
export type ReleaseCause = {
  app: string;
  deployment_id: string;
  revision?: number;
  baseline_id?: string;
  baseline_revision?: number;
  status: 'likely' | 'unclear' | 'no_failure' | 'no_code_change' | 'first_release' | 'unavailable';
  summary: string;
  /**
   * Traffic left this release for an earlier one.
   */
  rolled_back: boolean;
  rolled_back_at?: string;
  /**
   * Why it was rolled back, as the rollout recorded it.
   */
  reason?: string;
  failures: Array<ReleaseCauseFailure>;
  /**
   * The changes with evidence against them, the likeliest first.
   */
  suspects: Array<ReleaseCauseSuspect>;
  /**
   * The changes whose files were compared with the failures.
   */
  changes_checked: number;
  total_changes: number;
  /**
   * The settings that changed with the code.
   */
  other_changes?: string;
  note?: string;
};

