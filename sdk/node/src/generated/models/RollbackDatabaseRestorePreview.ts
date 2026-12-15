/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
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
};

