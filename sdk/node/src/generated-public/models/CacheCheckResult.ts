/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The HTTP status and cache decision observed during a live route check.
 */
export type CacheCheckResult = {
  /**
   * The HTTP status returned by the live request.
   */
  status: number;
  outcome: 'hit' | 'miss' | 'stale' | 'bypassed' | 'unconfirmed';
  reason?: 'credentials' | 'request_ineligible' | 'response_cache_control' | 'different_rule' | 'no_cache_decision';
  /**
   * The age of a confirmed cached response when available.
   */
  age_seconds?: number;
};

