/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Cache state and metadata from a gateway’s anonymous GET variant.
 */
export type CacheInspectResult = {
  state: 'fresh' | 'stale' | 'missing' | 'unavailable';
  /**
   * The tier with the entry or the last tier checked.
   */
  tier?: 'local' | 'shared';
  reason?: 'request_policy' | 'rule_mismatch' | 'routing_unavailable' | 'prepared_cache_unavailable' | 'shared_cache_unavailable' | 'cache_changed' | 'gateway_unavailable';
  /**
   * Age of an observed entry.
   */
  age_seconds?: number;
  /**
   * Whole seconds of freshness remaining for an observed entry.
   */
  fresh_for_seconds?: number;
  /**
   * A valid X-Content-Version header from the observed cached copy, when available.
   */
  content_version?: string;
};

