/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CacheRefreshImpact } from './CacheRefreshImpact.js';
import type { EdgeRuleCacheActivity } from './EdgeRuleCacheActivity.js';
import type { EdgeRuleHitStatsResponse } from './EdgeRuleHitStatsResponse.js';
/**
 * Per-rule match counts over a window.
 */
export type EdgeRuleStatsResponse = {
  window: '1h' | '24h' | '7d';
  since: string;
  rules: Array<EdgeRuleHitStatsResponse>;
  cache_activity?: EdgeRuleCacheActivity;
  cache_refresh_impact?: CacheRefreshImpact;
};

