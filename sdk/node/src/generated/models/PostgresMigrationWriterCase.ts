/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The result of exercising one application writer during a migration rehearsal.
 */
export type PostgresMigrationWriterCase = {
  name: string;
  status: 'passed' | 'failed' | 'unavailable' | 'not_run';
  code: string;
  check?: 'write' | 'parity' | 'legacy_read';
  sqlstate?: string;
  rows_affected?: number;
  /**
   * Commit-pinned local CLI arguments for this writer case.
   */
  verify_args?: Array<string>;
};

