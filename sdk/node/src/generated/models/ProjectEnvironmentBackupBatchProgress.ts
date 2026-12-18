/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Aggregate deliverability and verification progress for the saved batch.
 */
export type ProjectEnvironmentBackupBatchProgress = {
  evaluated_at: string;
  total_databases: number;
  verified_databases: number;
  satisfied_databases?: number;
  active_database_id?: string;
  active_phase?: 'exporting' | 'delivering' | 'awaiting_verification' | 'verifying' | 'cleaning_up';
  /**
   * Earliest expiry recorded in the reviewed at-risk plan.
   */
  earliest_reviewed_expiry?: string;
  estimate_status: 'estimated' | 'unknown' | 'complete';
  /**
   * Reason the remaining work could not be estimated.
   */
  estimate_reason?: string;
  /**
   * Lower estimate for remaining work at evaluated_at.
   */
  remaining_min_seconds?: number;
  /**
   * Upper estimate for remaining work at evaluated_at.
   */
  remaining_max_seconds?: number;
};

