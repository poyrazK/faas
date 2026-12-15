/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffPostgresRef } from './ReleaseDiffPostgresRef.js';
/**
 * A recorded PostgreSQL database change for a binding in runtime or migration scope.
 */
export type ProjectReleaseImpactPostgresSwitch = {
  scope: 'runtime' | 'migration';
  key: string;
  from: ReleaseDiffPostgresRef;
  to: ReleaseDiffPostgresRef;
};

