/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CacheWakeRefillControl } from './CacheWakeRefillControl.js';
import type { CacheWakeRefillEvidence } from './CacheWakeRefillEvidence.js';
import type { CacheWakeRefillImpact } from './CacheWakeRefillImpact.js';
/**
 * The public routes and wake policy for automatic cache refresh after a production cutover.
 */
export type CacheDeployPlan = {
  /**
   * Refill missing or near-expiry routes during an existing production wake window.
   */
  refill_after_wake?: boolean;
  /**
   * Saved plan version used to identify stale candidate checks.
   */
  readonly version?: string;
  /**
   * Enable the group for future full production cutovers. False removes the saved selection.
   */
  enabled: boolean;
  /**
   * Exact verified production hostname. Defaults to the app's Gregale hostname.
   */
  host?: string;
  /**
   * Required when enabled. Distinct rules for exact public GET paths on the same hostname.
   */
  rule_ids?: Array<string>;
  allow_wake?: boolean;
  /**
   * Keep an eligible previously verified snapshot for undo.
   */
  retain_previous?: boolean;
  /**
   * Optional Slack or email channels in this account for terminal production refresh failures and actionable canary cache holds.
   */
  notification_channel_ids?: Array<string>;
  /**
   * Prepare the saved group at the final production canary step. Omit to refresh after cutover. On preparation failure hold the split or continue with regular refresh.
   */
  canary_preparation_policy?: 'hold' | 'regular_refresh';
  /**
   * Per-rule after-wake settings keyed by cache rule ID.
   */
  readonly wake_refill_controls?: Record<string, CacheWakeRefillControl>;
  /**
   * Completed freshness windows and observed use over the last seven days of the current plan.
   */
  readonly wake_refill_evidence?: Record<string, CacheWakeRefillEvidence>;
  readonly wake_refill_impact?: CacheWakeRefillImpact;
};

