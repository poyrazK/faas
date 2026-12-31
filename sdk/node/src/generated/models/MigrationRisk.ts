/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One statement of a new SQL migration that can break or slow the serving release.
 */
export type MigrationRisk = {
  /**
   * What the statement does, such as column_dropped or index_build_blocks_writes.
   */
  code: string;
  effect: 'breaks_serving_release' | 'locks_table';
  /**
   * The migration file, relative to the source.
   */
  path: string;
  line?: number;
  schema?: string;
  table?: string;
  column?: string;
  /**
   * The safe way to make the change.
   */
  next_action: string;
};

