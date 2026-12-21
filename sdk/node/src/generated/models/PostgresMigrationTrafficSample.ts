/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Sanitized observation from a single runtime-role statement.
 */
export type PostgresMigrationTrafficSample = {
  status: 'completed' | 'failed' | 'lock_timeout' | 'lock_unavailable' | 'statement_timeout' | 'query_canceled';
  duration_ms: number;
  /**
   * PostgreSQL SQLSTATE when returned by the server.
   */
  sqlstate?: string;
  lock_wait_observed: boolean;
  blocked_by_migration: boolean;
};

