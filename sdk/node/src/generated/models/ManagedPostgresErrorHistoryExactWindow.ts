/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The database, time bounds and optional binding for an exact query error lookback.
 */
export type ManagedPostgresErrorHistoryExactWindow = {
  database_id: string;
  from: string;
  until: string;
  /**
   * Binding UUID or unattributed.
   */
  binding?: string;
};

