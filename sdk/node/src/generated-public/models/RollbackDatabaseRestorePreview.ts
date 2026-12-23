/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRestoreReadiness } from './ManagedPostgresRestoreReadiness.js';
import type { ReleaseDatabaseRef } from './ReleaseDatabaseRef.js';
import type { RollbackCrossedRelease } from './RollbackCrossedRelease.js';
/**
 * Read-only restore plan for an exact rollback pair. Writes after the restore point remain in the original database.
 */
export type RollbackDatabaseRestorePreview = {
  current_deployment_id: string;
  target_deployment_id: string;
  source_database: ReleaseDatabaseRef;
  /**
   * Suggested name for the restored copy.
   */
  target_name: string;
  /**
   * UTC point in time used for the copy.
   */
  restore_point: string;
  undone_releases: Array<RollbackCrossedRelease>;
  /**
   * Pass this hash as restore_plan_hash when confirming this restore.
   */
  restore_plan_hash?: string;
  /**
   * Ready permanent copy to reuse instead of creating a database.
   */
  reused_database_id?: string;
  restore_readiness?: ManagedPostgresRestoreReadiness;
  /**
   * Databases counted against the plan when checking a new copy.
   */
  databases_used?: number;
  /**
   * Permanent database limit when checking a new copy.
   */
  database_limit?: number;
  /**
   * Approval reserves a plan slot (plan), admits one extra copy (replacement) or pins an existing copy (reuse).
   */
  capacity_mode?: string;
  /**
   * Plan-limit grace for the original database after replacement.
   */
  source_grace_seconds?: number;
  /**
   * Latest recorded drill outcome for this source.
   */
  latest_drill_status?: string;
  /**
   * Last successful drill check for this source.
   */
  last_successful_drill_at?: string;
};

