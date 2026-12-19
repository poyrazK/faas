/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Named test of one exact column value in a local table on the drill copy.
 */
export type ManagedPostgresRestoreDrillRowCheck = {
  /**
   * Unique name within the drill.
   */
  name: string;
  kind: 'row_exists' | 'row_absent';
  table: string;
  key_column: string;
  /**
   * PostgreSQL text representation of the key with a limit of 256 UTF-8 bytes.
   */
  key_value: string;
};

