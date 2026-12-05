/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffPostgresChange } from './ReleaseDiffPostgresChange.js';
/**
 * Evidence and changes for one kind of managed PostgreSQL binding. Unknown sides are identified separately.
 */
export type ReleaseDiffPostgresBindings = {
  from_known: boolean;
  to_known: boolean;
  items: Array<ReleaseDiffPostgresChange>;
};

