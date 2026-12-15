/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Outcome of a PostgreSQL index migration under a synthetic writer transaction.
 */
export type PostgresMigrationLockProbe = {
  outcome: 'contention_observed' | 'no_contention_observed' | 'skipped';
  /**
   * Machine-readable reason when the probe was skipped.
   */
  code?: string;
  /**
   * Repository-relative migration filename.
   */
  path?: string;
  line?: number;
  schema?: string;
  table?: string;
  /**
   * Configured PostgreSQL lock timeout in milliseconds.
   */
  lock_budget_ms?: number;
  next_action?: string;
};

