/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Background cache work tied to the exact production rollback. The traffic switch completes independently.
 */
export type RollbackCacheStatus = {
  status: 'restoring' | 'restored' | 'refreshing' | 'refreshed' | 'failed';
  receipt_id?: string;
  /**
   * Whether the gateway observed a fresh cache hit within the first minute of this rollback.
   */
  first_hit_state?: 'collecting' | 'observed' | 'unavailable';
  /**
   * Milliseconds from cutover to the first observed fresh hit, sampled during the first minute.
   */
  first_fresh_hit_ms?: number;
};

