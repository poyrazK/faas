/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Outcome of one release's smoke query without the SQL or query results.
 */
export type PostgresMigrationSmoke = {
  status: 'passed' | 'failed';
  code?: string;
  sqlstate?: string;
};

