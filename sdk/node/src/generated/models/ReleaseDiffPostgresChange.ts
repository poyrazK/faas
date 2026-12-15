/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffPostgresRef } from './ReleaseDiffPostgresRef.js';
/**
 * Comparison of one environment key, including available historical bindings.
 */
export type ReleaseDiffPostgresChange = {
  key: string;
  change: 'added' | 'removed' | 'changed' | 'unchanged' | 'unknown';
  from?: ReleaseDiffPostgresRef;
  to?: ReleaseDiffPostgresRef;
  database_changed?: boolean;
  access_changed?: boolean;
  credential_change?: 'rotated' | 'replaced';
};

