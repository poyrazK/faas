/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Advisory finding from a candidate SQL migration.
 */
export type PostgresMigrationLockRisk = {
  code: 'index_build_blocks_writes' | 'column_type_change_may_rewrite' | 'migration_lock_analysis_unavailable';
  /**
   * Repository-relative path to the migration file.
   */
  path: string;
  line?: number;
  schema?: string;
  table?: string;
  next_action: string;
};

