/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One embedded table's progress. oldest_pending_at is present exactly when rows are pending.
 */
export type DataAPIEmbeddingTableReport = {
  table: string;
  /**
   * The embedding model the table uses.
   */
  model: string;
  /**
   * Rows waiting to be embedded.
   */
  pending: number;
  /**
   * Rows that failed every attempt, kept until queued again in SQL.
   */
  failed: number;
  /**
   * When the oldest waiting row was queued.
   */
  oldest_pending_at?: string;
  /**
   * The code of the latest failure.
   */
  last_failure_code?: string;
};

