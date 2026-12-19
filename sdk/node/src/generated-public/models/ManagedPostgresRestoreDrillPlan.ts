/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRestoreDrillBranchCapacity } from './ManagedPostgresRestoreDrillBranchCapacity.js';
import type { ManagedPostgresRestoreReadiness } from './ManagedPostgresRestoreReadiness.js';
/**
 * Read-only assessment of a possible managed PostgreSQL restore drill.
 */
export type ManagedPostgresRestoreDrillPlan = {
  source_database_id: string;
  status: 'ready' | 'blocked' | 'unknown';
  /**
   * Stable reason for the plan status.
   */
  code: string;
  /**
   * Explanation of the plan result.
   */
  detail: string;
  evaluated_at: string;
  restore_readiness?: ManagedPostgresRestoreReadiness;
  /**
   * Proposed point inside the reported bounds or the retention policy. An unknown verdict means the point still requires verification.
   */
  point_in_time?: string;
  /**
   * Table check to request when the drill starts.
   */
  expect_table?: string;
  branch_capacity?: ManagedPostgresRestoreDrillBranchCapacity;
  /**
   * Expiry interval of the drill copy.
   */
  copy_ttl_seconds: number;
  billing: 'standard_branch_usage';
  /**
   * Stable action code such as start_restore_drill or free_branch_slot.
   */
  next_action: string;
  /**
   * CLI argument vector including the executable and a reusable run ID. Present for a ready plan.
   */
  command_args?: Array<string>;
  /**
   * Optional CLI argument vector for explicitly testing an unconfirmed restore point within the retention policy. Starting the drill uses a short-lived branch slot and standard branch billing.
   */
  verification_command_args?: Array<string>;
};

