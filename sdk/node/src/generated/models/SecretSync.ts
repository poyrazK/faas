/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SecretSyncTarget } from './SecretSyncTarget.js';
/**
 * An ongoing secret sync. Never carries the token or a value.
 */
export type SecretSync = {
  id: string;
  provider: 'doppler' | '1password';
  source: string;
  target: SecretSyncTarget;
  prefix?: string;
  only: Array<string>;
  restart_on_change: boolean;
  interval_seconds: number;
  status: 'active' | 'failing' | 'paused_large_removal' | 'disabled';
  last_error_code?: 'provider_auth_failed' | 'provider_not_found' | 'provider_rate_limited' | 'provider_unavailable' | 'source_invalid' | 'target_limit';
  last_changed_keys: Array<string>;
  last_run_at?: string;
  last_success_at?: string;
  failing_since?: string;
  next_run_at: string;
  /**
   * The keys this sync manages.
   */
  keys: Array<string>;
  created_at: string;
  /**
   * Whether the sync has a Doppler webhook signing secret.
   */
  webhook_configured?: boolean;
};

