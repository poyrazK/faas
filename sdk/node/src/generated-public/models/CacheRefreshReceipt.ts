/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CacheCutoverActivity } from './CacheCutoverActivity.js';
import type { CacheRefreshUndo } from './CacheRefreshUndo.js';
import type { RuntimePolicyComponentStatus } from './RuntimePolicyComponentStatus.js';
/**
 * The outcome of a cache refresh or restore, including gateway confirmation when available.
 */
export type CacheRefreshReceipt = {
  id: string;
  /**
   * Primary cache rule used to read the receipt or request undo.
   */
  rule_id?: string;
  /**
   * Deployment verified by an automatic refresh.
   */
  deployment_id?: string;
  host: string;
  path: string;
  /**
   * All selected paths, including the primary path, for a grouped refresh.
   */
  paths?: Array<string>;
  /**
   * The release ID the caller asked Gregale to verify.
   */
  expected_release_id?: string;
  /**
   * The valid release ID returned by the failed route when it differs from the expected ID.
   */
  observed_release_id?: string;
  /**
   * Path that prevented the group from publishing, when known.
   */
  failed_path?: string;
  state: 'queued' | 'waiting_for_app' | 'refreshing' | 'publishing' | 'active' | 'failed';
  /**
   * Reason for a failed or no-longer-current replacement.
   */
  reason?: string;
  allow_wake: boolean;
  woke_app: boolean;
  created_at: string;
  /**
   * When the replacement entered the gateway publication ledger.
   */
  published_at?: string;
  /**
   * When the responses used by this receipt were prepared.
   */
  prepared_at?: string;
  /**
   * When the deployment took all production traffic.
   */
  cutover_at?: string;
  first_minute?: CacheCutoverActivity;
  /**
   * When the serving gateways had all acknowledged the replacement.
   */
  confirmed_at?: string;
  fresh_until?: string;
  revision?: number;
  gateway_progress?: RuntimePolicyComponentStatus;
  undo?: CacheRefreshUndo;
  /**
   * Receipt whose cached responses were restored.
   */
  restored_from_receipt_id?: string;
  /**
   * The failed production refresh attempt that this receipt retries.
   */
  retry_of_receipt_id?: string;
  /**
   * Whether the failed attempt is eligible to be retried on its production deployment.
   */
  retry_available?: boolean;
};

