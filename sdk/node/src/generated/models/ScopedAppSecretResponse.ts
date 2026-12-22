/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SecretRuntimeReloadObservation } from './SecretRuntimeReloadObservation.js';
/**
 * Per-row shape for the nested `secrets_by_scope` response
 * (the env_by_scope).
 * Same posture as AppSecretResponse but with an explicit
 * `scope` field that carries the scope name on the wire
 * so a CLI / dashboard can render "scope: staging" without
 * a second lookup. Value is NEVER echoed (same posture as
 * AppSecretResponse).
 *
 */
export type ScopedAppSecretResponse = {
  value_changed_at?: string;
  /**
   * Source of the provider sync that owns this key in this scope, such as doppler:shop/prd. Absent for a key set by hand.
   */
  synced_by?: string;
  scope: string;
  key: string;
  /**
   * Class applied to the named secret in this scope; ephemeral disables init and warm captures, build keeps it out of the running app.
   */
  secret_class: 'persistent' | 'ephemeral' | 'build';
  created_at: string;
  updated_at: string;
  /**
   * age-1.. recipient string of the host identity that sealed this row. Empty for rows sealed before migration 00166. Mirrors the `kid` field on the parent `AppSecretResponse` — see that schema for the cross-reference.
   */
  kid?: string;
  /**
   * 16-hex HMAC-SHA256(plaintext) keyed by the per-host host.hmac.key. Empty for older rows.
   */
  value_hash?: string;
  /**
   * Opaque monotonic version of the runtime value.
   */
  delivery_version: number;
  /**
   * Newest version confirmed in a successfully started runtime.
   */
  delivered_version?: number;
  delivery_status: 'pending' | 'delivered' | 'failed';
  last_delivery_attempt_at?: string;
  last_delivered_at?: string;
  last_delivery_error_code?: 'runtime_start_failed';
  last_delivered_wake_id?: string;
  last_delivered_instance_id?: string;
  /**
   * Secret version associated with the latest guest-init projection/signal observation; compare with delivery_version to detect stale status. Not an application acknowledgement.
   */
  last_runtime_reload_version?: number;
  last_runtime_reload_projection?: 'updated' | 'unchanged' | 'failed';
  /**
   * Guest-init sent/queued signal outcome; does not mean the application applied the new credentials.
   */
  last_runtime_reload_signal?: 'sent' | 'queued' | 'failed' | 'not_attempted';
  last_runtime_reload_at?: string;
  last_runtime_reload_error_code?: 'projection_failed' | 'signal_failed';
  last_runtime_reload_instance_id?: string;
  /**
   * For this scope, includes every active runtime authorized for the secret by its deployment, even before the runtime reports.
   */
  runtime_reload_observations?: Array<SecretRuntimeReloadObservation>;
  /**
   * Indicates whether this scoped row contains a complete authorized target set. Older control planes omit the marker, so acknowledgement waiters must fail closed.
   */
  runtime_reload_targets_complete?: boolean;
};

