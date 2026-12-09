/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One row in `GET /v1/secrets` — a sealed envelope on a specific
 * app. Plaintext NEVER appears here: only the
 * age-sealed envelope (base64). `app_id` and `app_slug` let the
 * dashboard render "foo-app / DATABASE_URL" without a parallel
 * `/v1/apps` round-trip. `scope` carries the
 * env-scope the row belongs to; the account-wide list
 * crosses scopes.
 *
 */
export type AccountAppSecretResponse = {
  /**
   * When the value last changed; a reseal or the same value set again does not count.
   */
  value_changed_at?: string;
  /**
   * Gregale provisions and rotates this credential; secret audits skip it.
   */
  managed?: boolean;
  app_id: string;
  app_slug: string;
  key: string;
  scope: string;
  /**
   * Retention treatment for this envelope: persistent values may be present in VM state, ephemeral values prohibit init and warm snapshot publication for the app scope, and build values reach builds only.
   */
  secret_class: 'persistent' | 'ephemeral' | 'build';
  /**
   * base64 age-sealed envelope. Plaintext NEVER appears on this wire.
   */
  ciphertext: string;
  created_at: string;
  updated_at: string;
  /**
   * 16-hex HMAC-SHA256(plaintext) keyed by the per-host host.hmac.key. Empty for older rows. Mirror of the AccountAppSecretResponse / ScopedAppSecretResponse field.
   */
  value_hash?: string;
};

