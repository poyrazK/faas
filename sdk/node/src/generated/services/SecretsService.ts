/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AppSecretListResponse } from '../models/AppSecretListResponse.js';
import type { AppSecretReferenceListResponse } from '../models/AppSecretReferenceListResponse.js';
import type { AppSecretReferenceResponse } from '../models/AppSecretReferenceResponse.js';
import type { AppSecretResponse } from '../models/AppSecretResponse.js';
import type { AppSecretRevocationResponse } from '../models/AppSecretRevocationResponse.js';
import type { ConfigRollbackResponse } from '../models/ConfigRollbackResponse.js';
import type { CreateSecretGroupLinkRequest } from '../models/CreateSecretGroupLinkRequest.js';
import type { CreateSecretGroupRequest } from '../models/CreateSecretGroupRequest.js';
import type { CreateSecretSyncRequest } from '../models/CreateSecretSyncRequest.js';
import type { DetachSecretSyncKeyRequest } from '../models/DetachSecretSyncKeyRequest.js';
import type { EnvExecResponse } from '../models/EnvExecResponse.js';
import type { ListSecretsForAccountResponse } from '../models/ListSecretsForAccountResponse.js';
import type { PutAppSecretReferenceRequest } from '../models/PutAppSecretReferenceRequest.js';
import type { PutAppSecretRequest } from '../models/PutAppSecretRequest.js';
import type { RotateAppSecretRequest } from '../models/RotateAppSecretRequest.js';
import type { RotateAppSecretResponse } from '../models/RotateAppSecretResponse.js';
import type { RunSecretSyncRequest } from '../models/RunSecretSyncRequest.js';
import type { SecretEntryRequest } from '../models/SecretEntryRequest.js';
import type { SecretEntryResponse } from '../models/SecretEntryResponse.js';
import type { SecretEntryStatus } from '../models/SecretEntryStatus.js';
import type { SecretEntryStatusRequest } from '../models/SecretEntryStatusRequest.js';
import type { SecretGroup } from '../models/SecretGroup.js';
import type { SecretGroupLink } from '../models/SecretGroupLink.js';
import type { SecretGroupLinksResponse } from '../models/SecretGroupLinksResponse.js';
import type { SecretGroupReachResponse } from '../models/SecretGroupReachResponse.js';
import type { SecretGroupResponse } from '../models/SecretGroupResponse.js';
import type { SecretGroupsResponse } from '../models/SecretGroupsResponse.js';
import type { SecretGroupValueResponse } from '../models/SecretGroupValueResponse.js';
import type { SecretGroupValueUndoResponse } from '../models/SecretGroupValueUndoResponse.js';
import type { SecretGroupValueVersionsResponse } from '../models/SecretGroupValueVersionsResponse.js';
import type { SecretHistoryPurgeResponse } from '../models/SecretHistoryPurgeResponse.js';
import type { SecretRotationPoliciesResponse } from '../models/SecretRotationPoliciesResponse.js';
import type { SecretRotationPolicy } from '../models/SecretRotationPolicy.js';
import type { SecretRotationReportResponse } from '../models/SecretRotationReportResponse.js';
import type { SecretSyncResponse } from '../models/SecretSyncResponse.js';
import type { SecretSyncsResponse } from '../models/SecretSyncsResponse.js';
import type { SetSecretGroupValueRequest } from '../models/SetSecretGroupValueRequest.js';
import type { SetSecretRotationPolicyRequest } from '../models/SetSecretRotationPolicyRequest.js';
import type { SetSecretSyncTokenRequest } from '../models/SetSecretSyncTokenRequest.js';
import type { CancelablePromise } from '../core/CancelablePromise.js';
import { OpenAPI } from '../core/OpenAPI.js';
import { request as __request } from '../core/request.js';
export class SecretsService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * Read runtime acknowledgements for a deleted secret.
   * Returns the value-free runtime roster captured at deletion and its latest application acknowledgement state.
   * @returns AppSecretRevocationResponse Durable secret revocation progress.
   * @throws ApiError
   */
  public static getSecretRevocation({
    slug,
    revocationId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Identifier returned by DELETE with Prefer: return=representation.
     */
    revocationId: string,
  }): CancelablePromise<AppSecretRevocationResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/secret-revocations/{revocation_id}',
      path: {
        'slug': slug,
        'revocation_id': revocationId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List sealed secrets on an app.
   * @returns AppSecretListResponse Sealed-secret envelopes on the app (plaintext never returned).
   * @throws ApiError
   */
  public static listSecrets({
    slug,
    scope,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Env-var scope. A domain-valid slug (1..40 chars,
     * lowercase alnum + dash, no leading/trailing dash) — e.g.
     * `default`, `staging`, `prod-eu`. Or the reserved sentinel
     * `__all__` on GET only, which returns the nested
     * `env_by_scope` response shape (every scope on the app).
     * Omitted = `scope=default` (legacy behaviour).
     *
     */
    scope?: string,
  }): CancelablePromise<AppSecretListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/secrets',
      path: {
        'slug': slug,
      },
      query: {
        'scope': scope,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List destination-to-source secret references in a registered environment.
   * Requires the same read permission and MFA posture as secret metadata. Returns names only and shared variable/reference quota usage.
   * @returns AppSecretReferenceListResponse References and the current catalog environment identity.
   * @throws ApiError
   */
  public static listAppSecretReferences({
    slug,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Registered project environment owning these references; default and __all__ are unavailable.
     */
    environment: string,
  }): CancelablePromise<AppSecretReferenceListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/secret-references',
      path: {
        'slug': slug,
      },
      query: {
        'environment': environment,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Select a scoped secret source for a destination environment key.
   * Requires secrets write permission and the same MFA posture as sealed secret writes. The named source must exist in
   * the exact environment and a plaintext variable cannot shadow the destination.
   * References share the cross-environment variable quota. The write retains the
   * observed catalog identity, invalidates scoped snapshots and applies on a future
   * cold wake. Git-owned fields require an active temporary override in enforce mode.
   *
   * @returns AppSecretReferenceResponse Stored reference names and catalog identity.
   * @throws ApiError
   */
  public static setAppSecretReference({
    slug,
    key,
    environment,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
    /**
     * Registered project environment owning these references; default and __all__ are unavailable.
     */
    environment: string,
    requestBody: PutAppSecretReferenceRequest,
  }): CancelablePromise<AppSecretReferenceResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/secret-references/{key}',
      path: {
        'slug': slug,
        'key': key,
      },
      query: {
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key | secret_not_found`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `Reference update rejected. code: environment_field_git_managed | secret_reference_conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Suppress a primary workload secret destination while preserving the sealed source.
   * Requires secrets write permission and the same MFA posture as sealed secret writes. Uses the observed catalog identity and the same Git ownership/override contract as PUT. An already suppressed unowned destination is an idempotent success. Removing a reference preserves the sealed value and records durable suppression of this destination on future cold wakes, including original deployment references and automatic delivery. PUT clears that suppression. Suppressed destinations have a separate bound of 1024 keys per application across environments and do not consume the variable quota.
   * @returns void
   * @throws ApiError
   */
  public static deleteAppSecretReference({
    slug,
    key,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
    /**
     * Registered project environment owning these references; default and __all__ are unavailable.
     */
    environment: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/secret-references/{key}',
      path: {
        'slug': slug,
        'key': key,
      },
      query: {
        'environment': environment,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `Reference removal rejected. code: environment_field_git_managed | secret_reference_conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Set a sealed secret.
   * Seals the plaintext value against the host X25519 recipient and
   * persists the ciphertext. The plaintext never lands in PG. Existing
   * snapshots are invalidated; running processes retain their current
   * environment until a cold wake or `POST /restart?fresh=true`.
   *
   * @returns AppSecretResponse The stored sealed-secret envelope.
   * @throws ApiError
   */
  public static setSecret({
    slug,
    key,
    requestBody,
    guard,
    scope,
    replaceKind,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
    /**
     * Secret payload — key name + plaintext. Sealed at rest; plaintext never returned.
     */
    requestBody: PutAppSecretRequest,
    /**
     * `false` opts this env or secret write out of the config guard: no guard opens, and a guard already watching the scope
     * closes as superseded. Omitted or `true` guards the change when the
     * scope has a live deployment.
     *
     */
    guard?: boolean,
    /**
     * Env-var scope. A domain-valid slug (1..40 chars,
     * lowercase alnum + dash, no leading/trailing dash) — e.g.
     * `default`, `staging`, `prod-eu`. Or the reserved sentinel
     * `__all__` on GET only, which returns the nested
     * `env_by_scope` response shape (every scope on the app).
     * Omitted = `scope=default` (legacy behaviour).
     *
     */
    scope?: string,
    /**
     * `true` lets this write change the key's kind: a sealed key becomes
     * plain (or the reverse) and the other kind's row is removed. Omitted,
     * a key held as the other kind answers 409 `env_key_kind_conflict`.
     *
     */
    replaceKind?: boolean,
  }): CancelablePromise<AppSecretResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/secrets/{key}',
      path: {
        'slug': slug,
        'key': key,
      },
      query: {
        'guard': guard,
        'scope': scope,
        'replace_kind': replaceKind,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `400 on PUT /v1/apps/{slug}/secrets/{key}?scope=... — any of {secret_invalid_key, env_scope_invalid, env_scope_reserved}.`,
        401: `code: unauthorized`,
        403: `code: plan_limit_secrets`,
        409: `env_key_kind_conflict: the key is a plain variable in this scope; repeat with ?replace_kind=true to seal it instead.`,
        413: `code: secret_value_too_large`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Delete a sealed secret.
   * Deletes the sealed value. The removed value is kept, sealed, for up to 30 days so a rollback or undo can restore it; pass `purge_history=true` to delete every retained value of the key as well. The legacy default is 204 No Content; send `Prefer: return=representation` to receive the durable, value-free acknowledgement record for the active authorized runtime roster.
   * @returns AppSecretRevocationResponse The sealed value was removed; returned when `Prefer: return=representation` is sent.
   * @throws ApiError
   */
  public static deleteSecret({
    slug,
    key,
    guard,
    scope,
    purgeHistory = false,
    prefer,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
    /**
     * `false` opts this env or secret write out of the config guard: no guard opens, and a guard already watching the scope
     * closes as superseded. Omitted or `true` guards the change when the
     * scope has a live deployment.
     *
     */
    guard?: boolean,
    /**
     * Env-var scope. A domain-valid slug (1..40 chars,
     * lowercase alnum + dash, no leading/trailing dash) — e.g.
     * `default`, `staging`, `prod-eu`. Or the reserved sentinel
     * `__all__` on GET only, which returns the nested
     * `env_by_scope` response shape (every scope on the app).
     * Omitted = `scope=default` (legacy behaviour).
     *
     */
    scope?: string,
    /**
     * Also delete every retained earlier value of the key, for example after a leak.
     */
    purgeHistory?: boolean,
    /**
     * Request the revocation receipt instead of the legacy empty response.
     */
    prefer?: 'return=representation',
  }): CancelablePromise<AppSecretRevocationResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/secrets/{key}',
      path: {
        'slug': slug,
        'key': key,
      },
      headers: {
        'Prefer': prefer,
      },
      query: {
        'guard': guard,
        'scope': scope,
        'purge_history': purgeHistory,
      },
      errors: {
        400: `400 on DELETE /v1/apps/{slug}/secrets/{key}?scope=... — any of {secret_invalid_key, secret_not_found, env_scope_invalid, env_scope_reserved}.`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Re-seal a sealed secret under the current host identity.
   * Re-seals the `(app_id, key)` row under the current host X25519
   * recipient and stamps the kid column. Emits `secret.rotated`
   * audit kind when the row already had a value; emits `secret.set`
   * when the row was previously empty (first-time rotation). The
   * same byte cap as PUT applies (`SecretValueMaxBytes`). Existing
   * snapshots are invalidated after the write.
   *
   * @returns RotateAppSecretResponse The rotated sealed-secret envelope.
   * @throws ApiError
   */
  public static rotateAppSecret({
    slug,
    key,
    requestBody,
    guard,
    scope,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
    /**
     * New plaintext value. Sealed at rest server-side; plaintext never returned.
     */
    requestBody: RotateAppSecretRequest,
    /**
     * `false` opts this env or secret write out of the config guard: no guard opens, and a guard already watching the scope
     * closes as superseded. Omitted or `true` guards the change when the
     * scope has a live deployment.
     *
     */
    guard?: boolean,
    /**
     * Env-var scope. A domain-valid slug (1..40 chars,
     * lowercase alnum + dash, no leading/trailing dash) — e.g.
     * `default`, `staging`, `prod-eu`. Or the reserved sentinel
     * `__all__` on GET only, which returns the nested
     * `env_by_scope` response shape (every scope on the app).
     * Omitted = `scope=default` (legacy behaviour).
     *
     */
    scope?: string,
  }): CancelablePromise<RotateAppSecretResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/secrets/{key}/rotate',
      path: {
        'slug': slug,
        'key': key,
      },
      query: {
        'guard': guard,
        'scope': scope,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `400 on POST /v1/apps/{slug}/secrets/{key}/rotate?scope=... — any of {secret_invalid_key, secret_not_found, env_scope_invalid, env_scope_reserved}.`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        413: `code: secret_value_too_large`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Restore a sealed secret's previous value.
   * Restores the newest retained earlier value of the key that differs
   * from the current one, as a config rollback to the revision that
   * recorded it. Earlier values are kept sealed for 30 days, at most 10
   * per key; plaintext is never returned.
   *
   * @returns ConfigRollbackResponse The rollback that restored the value.
   * @throws ApiError
   */
  public static undoAppSecret({
    slug,
    key,
    guard,
    scope,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
    /**
     * `false` opts this env or secret write out of the config guard: no guard opens, and a guard already watching the scope
     * closes as superseded. Omitted or `true` guards the change when the
     * scope has a live deployment.
     *
     */
    guard?: boolean,
    /**
     * Env-var scope. A domain-valid slug (1..40 chars,
     * lowercase alnum + dash, no leading/trailing dash) — e.g.
     * `default`, `staging`, `prod-eu`. Or the reserved sentinel
     * `__all__` on GET only, which returns the nested
     * `env_by_scope` response shape (every scope on the app).
     * Omitted = `scope=default` (legacy behaviour).
     *
     */
    scope?: string,
  }): CancelablePromise<ConfigRollbackResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/secrets/{key}/undo',
      path: {
        'slug': slug,
        'key': key,
      },
      query: {
        'guard': guard,
        'scope': scope,
      },
      errors: {
        400: `Invalid key or scope: any of {secret_invalid_key, env_scope_invalid, env_scope_reserved}.`,
        401: `code: unauthorized`,
        404: `The app does not exist, or no earlier value is retained (secret_version_not_retained).`,
        409: `Configuration changed while restoring; refresh and retry.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Destroy a sealed secret's retained earlier values.
   * Deletes every retained earlier value of the key and keeps its current
   * value, so a leaked value can be destroyed after a rotation without
   * removing the key the app still reads. `undo` and rollbacks can no
   * longer restore the destroyed values. No configuration changes, so no
   * config revision is written. A key with no earlier values purges
   * nothing.
   *
   * @returns SecretHistoryPurgeResponse How many earlier values were destroyed.
   * @throws ApiError
   */
  public static purgeAppSecretHistory({
    slug,
    key,
    scope,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
    /**
     * Env-var scope. A domain-valid slug (1..40 chars,
     * lowercase alnum + dash, no leading/trailing dash) — e.g.
     * `default`, `staging`, `prod-eu`. Or the reserved sentinel
     * `__all__` on GET only, which returns the nested
     * `env_by_scope` response shape (every scope on the app).
     * Omitted = `scope=default` (legacy behaviour).
     *
     */
    scope?: string,
  }): CancelablePromise<SecretHistoryPurgeResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/secrets/{key}/versions',
      path: {
        'slug': slug,
        'key': key,
      },
      query: {
        'scope': scope,
      },
      errors: {
        400: `Invalid key or scope of the purge: any of {secret_invalid_key, env_scope_invalid, env_scope_reserved}.`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Open a non-production environment's values for a local command.
   * Returns every variable of a non-production scope, sealed values
   * included, for `gregale env exec`. The caller
   * is a person: a browser session that passed an authenticator check in
   * the last 15 minutes, or their own full-access key with a current code
   * in `Gregale-MFA-Code`. Deploy tokens, agent connections and limited
   * keys are refused. Production and
   * protected environments are always refused. Owners and admins only.
   * Each open is audited and limited per person per hour. The answer is
   * sent with `Cache-Control: no-store`.
   *
   * @returns EnvExecResponse The scope's variables; sealed values win over plain ones.
   * @throws ApiError
   */
  public static openAppEnvForExec({
    slug,
    scope,
    gregaleMfaCode,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Env-var scope. A domain-valid slug (1..40 chars,
     * lowercase alnum + dash, no leading/trailing dash) — e.g.
     * `default`, `staging`, `prod-eu`. Or the reserved sentinel
     * `__all__` on GET only, which returns the nested
     * `env_by_scope` response shape (every scope on the app).
     * Omitted = `scope=default` (legacy behaviour).
     *
     */
    scope?: string,
    /**
     * A current code from the caller's authenticator app. Required when
     * the caller authenticates with their own full-access key (the CLI);
     * each code opens once. Browser sessions use their step-up instead.
     *
     */
    gregaleMfaCode?: string,
  }): CancelablePromise<EnvExecResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/env/exec',
      path: {
        'slug': slug,
      },
      headers: {
        'Gregale-MFA-Code': gregaleMfaCode,
      },
      query: {
        'scope': scope,
      },
      errors: {
        400: `Invalid scope: any of {env_scope_invalid, env_scope_reserved}.`,
        401: `Not signed in, or the authenticator code did not match or was already used (mfa_invalid_code).`,
        403: `Refused: any of {step_up_required, env_exec_session_required, env_exec_mfa_code_required, env_exec_production_refused, mfa_required, forbidden}.`,
        404: `The app does not exist.`,
        429: `Too many opens this hour (env_exec_rate_limited), or the request rate limit.`,
        503: `Env exec is off on this deployment (env_exec_unavailable), or secretd is unreachable.`,
      },
    });
  }
  /**
   * Ask the signed-in account owner to enter a secret on a one-time page.
   * @returns SecretEntryResponse Private bridge response; ticket and exchange_code must never be returned to an agent.
   * @throws ApiError
   */
  public static requestSecretEntry({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SecretEntryRequest,
  }): CancelablePromise<SecretEntryResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/secret-requests',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Privately check whether the owner has set a requested secret; never returns the value.
   * @returns SecretEntryStatus Pending or set.
   * @throws ApiError
   */
  public static getSecretEntryStatus({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SecretEntryStatusRequest,
  }): CancelablePromise<SecretEntryStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/secret-requests/status',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        410: `code: upload_session_expired — the resumable-upload session has been swept by the reaper and cannot be appended to or committed. The CLI is expected to detect this on the first PATCH/COMMIT after expiry and mint a fresh session.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List your own secret groups.
   * Names and key counts of your own secret groups. A group is a named set
   * of sealed values shared across projects and apps.
   *
   * @returns SecretGroupsResponse The groups and the plan's group limit.
   * @throws ApiError
   */
  public static listSecretGroups(): CancelablePromise<SecretGroupsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/secret-groups',
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Create an empty secret group.
   * Creates an empty group; set its keys afterwards.
   * @returns SecretGroup The new group.
   * @throws ApiError
   */
  public static createSecretGroup({
    requestBody,
  }: {
    requestBody: CreateSecretGroupRequest,
  }): CancelablePromise<SecretGroup> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/secret-groups',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: plan_limit_secret_groups`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Read a secret group and its keys.
   * Metadata of the group and its keys; values are write-only and never returned.
   * @returns SecretGroupResponse The group, its keys and the plan's per-group key limit.
   * @throws ApiError
   */
  public static getSecretGroup({
    name,
  }: {
    /**
     * Name of the group to read or delete.
     */
    name: string,
  }): CancelablePromise<SecretGroupResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/secret-groups/{name}',
      path: {
        'name': name,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Delete a secret group and its values.
   * Deletes the group and every value it holds.
   * @returns void
   * @throws ApiError
   */
  public static deleteSecretGroup({
    name,
  }: {
    /**
     * Name of the group to read or delete.
     */
    name: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/secret-groups/{name}',
      path: {
        'name': name,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Set a key of a secret group.
   * Seals the value for the fleet under the group's owner and creates the
   * key or replaces its value. Platform identity keys are rejected.
   *
   * @returns SecretGroupValueResponse The stored group key's metadata.
   * @throws ApiError
   */
  public static setSecretGroupValue({
    name,
    key,
    requestBody,
  }: {
    /**
     * Name of the group whose key is set or removed.
     */
    name: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
    requestBody: SetSecretGroupValueRequest,
  }): CancelablePromise<SecretGroupValueResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/secret-groups/{name}/values/{key}',
      path: {
        'name': name,
        'key': key,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: plan_limit_secret_group_keys`,
        404: `code: not_found`,
        409: `code: conflict`,
        413: `code: secret_value_too_large`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Remove a key from a secret group.
   * Removes one key and its value from the group. The removed value is retained for undo unless `purge_history=true`.
   * @returns void
   * @throws ApiError
   */
  public static deleteSecretGroupValue({
    name,
    key,
    purgeHistory = false,
  }: {
    /**
     * Name of the group whose key is set or removed.
     */
    name: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
    /**
     * Also destroy every retained earlier value of the key, so undo can no longer restore it.
     */
    purgeHistory?: boolean,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/secret-groups/{name}/values/{key}',
      path: {
        'name': name,
        'key': key,
      },
      query: {
        'purge_history': purgeHistory,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Replace the value of an existing key of a secret group.
   * Like PUT on the group key, but an unknown key is 404 instead of being created.
   * @returns SecretGroupValueResponse The rotated group key's metadata, with its new version.
   * @throws ApiError
   */
  public static rotateSecretGroupValue({
    name,
    key,
    requestBody,
  }: {
    /**
     * Name of the group whose key is rotated.
     */
    name: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
    requestBody: SetSecretGroupValueRequest,
  }): CancelablePromise<SecretGroupValueResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/secret-groups/{name}/values/{key}/rotate',
      path: {
        'name': name,
        'key': key,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        413: `code: secret_value_too_large`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List an organization's secret groups.
   * Names and key counts of an organization's secret groups. A group is a named set
   * of sealed values shared across projects and apps.
   *
   * @returns SecretGroupsResponse The organization groups and the plan's group limit.
   * @throws ApiError
   */
  public static listOrgSecretGroups({
    organization,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
  }): CancelablePromise<SecretGroupsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/secret-groups',
      path: {
        'organization': organization,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Create an empty secret group of an organization.
   * Creates an empty organization group; set its keys afterwards.
   * @returns SecretGroup The new organization group.
   * @throws ApiError
   */
  public static createOrgSecretGroup({
    organization,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    requestBody: CreateSecretGroupRequest,
  }): CancelablePromise<SecretGroup> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/secret-groups',
      path: {
        'organization': organization,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: plan_limit_secret_groups`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Read a secret group of an organization and its keys.
   * Metadata of the organization group and its keys; values are write-only and never returned.
   * @returns SecretGroupResponse The organization group, its keys and the plan's per-group key limit.
   * @throws ApiError
   */
  public static getOrgSecretGroup({
    organization,
    name,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Name of the organization group to read or delete.
     */
    name: string,
  }): CancelablePromise<SecretGroupResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/secret-groups/{name}',
      path: {
        'organization': organization,
        'name': name,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Delete a secret group of an organization and its values.
   * Deletes the organization group and every value it holds.
   * @returns void
   * @throws ApiError
   */
  public static deleteOrgSecretGroup({
    organization,
    name,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Name of the organization group to read or delete.
     */
    name: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{organization}/secret-groups/{name}',
      path: {
        'organization': organization,
        'name': name,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Set a key of a secret group of an organization.
   * Seals the value for the fleet under the organization group's owner and creates the
   * key or replaces its value. Platform identity keys are rejected.
   *
   * @returns SecretGroupValueResponse The stored organization group key's metadata.
   * @throws ApiError
   */
  public static setOrgSecretGroupValue({
    organization,
    name,
    key,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Name of the organization group whose key is set or removed.
     */
    name: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
    requestBody: SetSecretGroupValueRequest,
  }): CancelablePromise<SecretGroupValueResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/secret-groups/{name}/values/{key}',
      path: {
        'organization': organization,
        'name': name,
        'key': key,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: plan_limit_secret_group_keys`,
        404: `code: not_found`,
        409: `code: conflict`,
        413: `code: secret_value_too_large`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Remove a key from a secret group of an organization.
   * Removes one key and its value from the organization group.
   * @returns void
   * @throws ApiError
   */
  public static deleteOrgSecretGroupValue({
    organization,
    name,
    key,
    purgeHistory = false,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Name of the organization group whose key is set or removed.
     */
    name: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
    /**
     * Also destroy every retained earlier value of the organization group key, so undo can no longer restore it.
     */
    purgeHistory?: boolean,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{organization}/secret-groups/{name}/values/{key}',
      path: {
        'organization': organization,
        'name': name,
        'key': key,
      },
      query: {
        'purge_history': purgeHistory,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Replace the value of an existing key of a secret group of an organization.
   * Like PUT on the organization group key, but an unknown key is 404 instead of being created.
   * @returns SecretGroupValueResponse The rotated organization group key's metadata, with its new version.
   * @throws ApiError
   */
  public static rotateOrgSecretGroupValue({
    organization,
    name,
    key,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Name of the organization group whose key is rotated.
     */
    name: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
    requestBody: SetSecretGroupValueRequest,
  }): CancelablePromise<SecretGroupValueResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/secret-groups/{name}/values/{key}/rotate',
      path: {
        'organization': organization,
        'name': name,
        'key': key,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        413: `code: secret_value_too_large`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List where a secret group is linked.
   * The project environments and app scopes that receive the group's keys.
   * @returns SecretGroupLinksResponse The group's links and the per-group link limit.
   * @throws ApiError
   */
  public static listSecretGroupLinks({
    name,
  }: {
    /**
     * Name of the group whose links are listed or added.
     */
    name: string,
  }): CancelablePromise<SecretGroupLinksResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/secret-groups/{name}/links',
      path: {
        'name': name,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Link a secret group to a project environment or an app scope.
   * Every service of the project environment, or the app in the scope,
   * receives the group's keys from its next start. Environment links rank
   * below the environment's own secrets, app links above them, and any
   * variable or app secret wins. A key another group already gives the
   * same target at the same level is refused with
   * secret_group_key_conflict. Linking an existing link returns it.
   *
   * @returns SecretGroupLink The group was already linked there; the existing link.
   * @throws ApiError
   */
  public static linkSecretGroup({
    name,
    requestBody,
  }: {
    /**
     * Name of the group whose links are listed or added.
     */
    name: string,
    requestBody: CreateSecretGroupLinkRequest,
  }): CancelablePromise<SecretGroupLink> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/secret-groups/{name}/links',
      path: {
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: plan_limit_secret_group_links`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Remove one link of a secret group.
   * The group's keys stop reaching that target from its next start.
   * @returns void
   * @throws ApiError
   */
  public static unlinkSecretGroup({
    name,
    link,
  }: {
    /**
     * Name of the group to unlink.
     */
    name: string,
    /**
     * ID of the group link to remove.
     */
    link: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/secret-groups/{name}/links/{link}',
      path: {
        'name': name,
        'link': link,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List where a secret group of an organization is linked.
   * The project environments and app scopes that receive the organization group's keys.
   * @returns SecretGroupLinksResponse The organization group's links and the per-group link limit.
   * @throws ApiError
   */
  public static listOrgSecretGroupLinks({
    organization,
    name,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Name of the organization group whose links are listed or added.
     */
    name: string,
  }): CancelablePromise<SecretGroupLinksResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/secret-groups/{name}/links',
      path: {
        'organization': organization,
        'name': name,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Link a secret group of an organization to a project environment or an app scope.
   * Every service of the project environment, or the app in the scope,
   * receives the organization group's keys from its next start. Environment links rank
   * below the environment's own secrets, app links above them, and any
   * variable or app secret wins. A key another organization group already gives the
   * same target at the same level is refused with
   * secret_group_key_conflict. Linking an existing link returns it.
   *
   * @returns SecretGroupLink The organization group was already linked there; the existing link.
   * @throws ApiError
   */
  public static linkOrgSecretGroup({
    organization,
    name,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Name of the organization group whose links are listed or added.
     */
    name: string,
    requestBody: CreateSecretGroupLinkRequest,
  }): CancelablePromise<SecretGroupLink> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/secret-groups/{name}/links',
      path: {
        'organization': organization,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: plan_limit_secret_group_links`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Remove one link of a secret group of an organization.
   * The organization group's keys stop reaching that target from its next start.
   * @returns void
   * @throws ApiError
   */
  public static unlinkOrgSecretGroup({
    organization,
    name,
    link,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Name of the organization group to unlink.
     */
    name: string,
    /**
     * ID of the organization group link to remove.
     */
    link: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{organization}/secret-groups/{name}/links/{link}',
      path: {
        'organization': organization,
        'name': name,
        'link': link,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List the apps a secret group reaches.
   * Every app and deployment scope that receives the group's keys, with how
   * many of its instances have booted and how many booted before the
   * group's latest value change, which keep an older value until they boot
   * again.
   *
   * @returns SecretGroupReachResponse The app scopes the group reaches.
   * @throws ApiError
   */
  public static getSecretGroupReach({
    name,
  }: {
    /**
     * Name of the group whose reach is listed.
     */
    name: string,
  }): CancelablePromise<SecretGroupReachResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/secret-groups/{name}/reach',
      path: {
        'name': name,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List the apps a secret group of an organization reaches.
   * Every app and deployment scope that receives the organization group's keys, with how
   * many of its instances have booted and how many booted before the
   * organization group's latest value change, which keep an older value until they boot
   * again.
   *
   * @returns SecretGroupReachResponse The app scopes the organization group reaches.
   * @throws ApiError
   */
  public static getOrgSecretGroupReach({
    organization,
    name,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Name of the organization group whose reach is listed.
     */
    name: string,
  }): CancelablePromise<SecretGroupReachResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/secret-groups/{name}/reach',
      path: {
        'organization': organization,
        'name': name,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List your own secret rotation policies.
   * Rotation policies say how often a sealed key should get a new value: one
   * key of an app scope, of a secret group or of a project environment, plus
   * an owner default for every key without its own policy. Policies only
   * report overdue keys; they never rotate or block anything.
   *
   * @returns SecretRotationPoliciesResponse The policies, the owner default's interval and the policy limit.
   * @throws ApiError
   */
  public static listSecretRotationPolicies(): CancelablePromise<SecretRotationPoliciesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/secret-rotation-policies',
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Create or replace a secret rotation policy.
   * Names exactly one target: `default`, `app` (with an optional `scope`),
   * `group`, or `project` and `environment`; every target but the default
   * names a `key`.
   *
   * @returns SecretRotationPolicy The stored policy.
   * @throws ApiError
   */
  public static setSecretRotationPolicy({
    requestBody,
  }: {
    requestBody: SetSecretRotationPolicyRequest,
  }): CancelablePromise<SecretRotationPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/secret-rotation-policies',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: secret_rotation_policy_limit`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Clear a secret rotation policy.
   * The target is named in the query string as for a PUT body.
   * @returns void
   * @throws ApiError
   */
  public static deleteSecretRotationPolicy({
    app,
    scope,
    group,
    project,
    environment,
    _default,
    key,
  }: {
    /**
     * Slug of the app whose key the policy covers.
     */
    app?: string,
    /**
     * Deployment scope of the app key (default: default).
     */
    scope?: string,
    /**
     * Name of the secret group whose key the policy covers.
     */
    group?: string,
    /**
     * Slug of the project whose environment key the policy covers.
     */
    project?: string,
    /**
     * Slug of the project environment.
     */
    environment?: string,
    /**
     * Clear the owner default instead of one key's policy.
     */
    _default?: boolean,
    /**
     * Key whose policy to clear; absent for the owner default.
     */
    key?: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/secret-rotation-policies',
      query: {
        'app': app,
        'scope': scope,
        'group': group,
        'project': project,
        'environment': environment,
        'default': _default,
        'key': key,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List an organization's secret rotation policies.
   * Same as the personal listing, for the organization's apps, groups and projects.
   *
   * @returns SecretRotationPoliciesResponse The organization policies, the organization owner default's interval and the policy limit.
   * @throws ApiError
   */
  public static listOrgSecretRotationPolicies({
    organization,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
  }): CancelablePromise<SecretRotationPoliciesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/secret-rotation-policies',
      path: {
        'organization': organization,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Create or replace an organization secret rotation policy.
   * Same as the personal PUT, for a target the organization owns.
   *
   * @returns SecretRotationPolicy The stored organization policy.
   * @throws ApiError
   */
  public static setOrgSecretRotationPolicy({
    organization,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    requestBody: SetSecretRotationPolicyRequest,
  }): CancelablePromise<SecretRotationPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/secret-rotation-policies',
      path: {
        'organization': organization,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: secret_rotation_policy_limit`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Clear an organization secret rotation policy.
   * Same as the personal DELETE, for a target the organization owns.
   * @returns void
   * @throws ApiError
   */
  public static deleteOrgSecretRotationPolicy({
    organization,
    app,
    scope,
    group,
    project,
    environment,
    _default,
    key,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Slug of the organization app.
     */
    app?: string,
    /**
     * Deployment scope of the organization app key.
     */
    scope?: string,
    /**
     * Name of the organization secret group.
     */
    group?: string,
    /**
     * Slug of the organization project.
     */
    project?: string,
    /**
     * Slug of the organization project environment.
     */
    environment?: string,
    /**
     * Clear the organization default.
     */
    _default?: boolean,
    /**
     * Key whose organization policy to clear.
     */
    key?: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{organization}/secret-rotation-policies',
      path: {
        'organization': organization,
      },
      query: {
        'app': app,
        'scope': scope,
        'group': group,
        'project': project,
        'environment': environment,
        'default': _default,
        'key': key,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Report your own keys that have a rotation policy.
   * Every sealed key covered by a rotation policy (its own or the owner
   * default): app secrets, secret-group values and project environment
   * secrets, with when the value last changed, when it is due and whether
   * it is ok, due soon or overdue. Most overdue first. Never a value.
   *
   * @returns SecretRotationReportResponse The keys with a policy and the overdue and due-soon counts.
   * @throws ApiError
   */
  public static getSecretRotationReport({
    status,
  }: {
    /**
     * Only keys with this status.
     */
    status?: 'ok' | 'due_soon' | 'overdue',
  }): CancelablePromise<SecretRotationReportResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/secrets/rotation',
      query: {
        'status': status,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Report an organization's keys that have a rotation policy.
   * Same as the personal report, for the keys the organization owns.
   * @returns SecretRotationReportResponse The organization keys with a policy and their counts.
   * @throws ApiError
   */
  public static getOrgSecretRotationReport({
    organization,
    status,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Only organization keys with this status.
     */
    status?: 'ok' | 'due_soon' | 'overdue',
  }): CancelablePromise<SecretRotationReportResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/secrets/rotation',
      path: {
        'organization': organization,
      },
      query: {
        'status': status,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Report the keys with a rotation policy that an app reads.
   * The keys with a policy that the app reads in a deployment scope: its
   * own secrets, values of secret groups linked to it or to its project
   * environment, and that environment's secrets. `gregale deploy` warns
   * with it; nothing is blocked.
   *
   * @returns SecretRotationReportResponse The app's keys with a policy and their counts.
   * @throws ApiError
   */
  public static getAppSecretRotationReport({
    slug,
    scope,
  }: {
    /**
     * Slug of the app whose keys to report.
     */
    slug: string,
    /**
     * Deployment scope (default: default).
     */
    scope?: string,
  }): CancelablePromise<SecretRotationReportResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/secrets/rotation',
      path: {
        'slug': slug,
      },
      query: {
        'scope': scope,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Create or replace the rotation policy of one app key.
   * The app route resolves an organization app through the app's own
   * access check, so any member who may manage the app's secrets sets its
   * policies without naming the organization. Only `every_days` is read
   * from the body; the path and `scope` name the target.
   *
   * @returns SecretRotationPolicy The app key's stored policy.
   * @throws ApiError
   */
  public static setAppSecretRotationPolicy({
    slug,
    key,
    requestBody,
    scope,
  }: {
    /**
     * Slug of the app that reads the key.
     */
    slug: string,
    /**
     * Key the policy covers.
     */
    key: string,
    requestBody: SetSecretRotationPolicyRequest,
    /**
     * Deployment scope of the key (default: default).
     */
    scope?: string,
  }): CancelablePromise<SecretRotationPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/secrets/{key}/rotation',
      path: {
        'slug': slug,
        'key': key,
      },
      query: {
        'scope': scope,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: secret_rotation_policy_limit`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Clear the rotation policy of one app key.
   * Clears the policy the key's own PUT set. The key falls back to the
   * owner default, if one is set. Works on an app in its delete grace
   * period, so a policy it left behind can be removed.
   *
   * @returns void
   * @throws ApiError
   */
  public static deleteAppSecretRotationPolicy({
    slug,
    key,
    scope,
  }: {
    /**
     * Slug of the app that reads the key.
     */
    slug: string,
    /**
     * Key the policy covers.
     */
    key: string,
    /**
     * Deployment scope of the key (default: default).
     */
    scope?: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/secrets/{key}/rotation',
      path: {
        'slug': slug,
        'key': key,
      },
      query: {
        'scope': scope,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List the retained earlier values of a key of a secret group.
   * The key's current metadata and its earlier values, newest first:
   * metadata only, never a value. Earlier values are kept for 30 days, at
   * most 10 per key; unsetting the key with `purge_history=true` or
   * deleting the group destroys them.
   *
   * @returns SecretGroupValueVersionsResponse The key's current metadata and retained earlier values.
   * @throws ApiError
   */
  public static listSecretGroupValueVersions({
    name,
    key,
  }: {
    /**
     * Name of the group whose key history is listed.
     */
    name: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
  }): CancelablePromise<SecretGroupValueVersionsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/secret-groups/{name}/values/{key}/versions',
      path: {
        'name': name,
        'key': key,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Destroy the retained earlier values of a key of a secret group.
   * Deletes every retained earlier value of the key and keeps its current
   * value, so a leaked value can be destroyed after a rotation without
   * unsetting the key linked apps still read. `undo` can no longer bring
   * the destroyed values back. A key with no earlier values purges nothing.
   *
   * @returns SecretHistoryPurgeResponse How many earlier values of the group key were destroyed.
   * @throws ApiError
   */
  public static purgeSecretGroupValueHistory({
    name,
    key,
  }: {
    /**
     * Name of the group whose key history is listed.
     */
    name: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
  }): CancelablePromise<SecretHistoryPurgeResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/secret-groups/{name}/values/{key}/versions',
      path: {
        'name': name,
        'key': key,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Restore the previous value of a key of a secret group.
   * Copies back the newest retained value that differs from the current
   * one (or, for an unset key, the value it had), so every app the group
   * reaches reads it at its next boot. The replaced value is retained in
   * turn, so undoing again swaps back: undo toggles between the last two values. 404
   * `secret_version_not_retained` when nothing earlier is retained.
   *
   * @returns SecretGroupValueUndoResponse The key's metadata after the restore, and the version restored.
   * @throws ApiError
   */
  public static undoSecretGroupValue({
    name,
    key,
  }: {
    /**
     * Name of the group whose key is restored.
     */
    name: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
  }): CancelablePromise<SecretGroupValueUndoResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/secret-groups/{name}/values/{key}/undo',
      path: {
        'name': name,
        'key': key,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: plan_limit_secret_group_keys`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List the retained earlier values of a key of a secret group of an organization.
   * The organization group key's current metadata and its earlier values, newest first:
   * metadata only, never a value. Earlier values are kept for 30 days, at
   * most 10 per key; unsetting the key with `purge_history=true` or
   * deleting the group destroys them.
   *
   * @returns SecretGroupValueVersionsResponse The organization group key's current metadata and retained earlier values.
   * @throws ApiError
   */
  public static listOrgSecretGroupValueVersions({
    organization,
    name,
    key,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Name of the organization group whose key history is listed.
     */
    name: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
  }): CancelablePromise<SecretGroupValueVersionsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/secret-groups/{name}/values/{key}/versions',
      path: {
        'organization': organization,
        'name': name,
        'key': key,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Destroy the retained earlier values of a key of a secret group of an organization.
   * For an organization group, deletes every retained earlier value of the key and keeps its current
   * value, so a leaked value can be destroyed after a rotation without
   * unsetting the key linked apps still read. `undo` can no longer bring
   * the destroyed values back. A key with no earlier values purges nothing.
   *
   * @returns SecretHistoryPurgeResponse How many earlier values of the organization group key were destroyed.
   * @throws ApiError
   */
  public static purgeOrgSecretGroupValueHistory({
    organization,
    name,
    key,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Name of the organization group whose key history is listed.
     */
    name: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
  }): CancelablePromise<SecretHistoryPurgeResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{organization}/secret-groups/{name}/values/{key}/versions',
      path: {
        'organization': organization,
        'name': name,
        'key': key,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Restore the previous value of a key of a secret group of an organization.
   * For an organization group, copies back the newest retained value that differs from the current
   * one (or, for an unset key, the value it had), so every app the group
   * reaches reads it at its next boot. The replaced value is retained in
   * turn, so undoing again swaps back: undo toggles between the last two values. 404
   * `secret_version_not_retained` when nothing earlier is retained.
   *
   * @returns SecretGroupValueUndoResponse The organization group key's metadata after the restore, and the version restored.
   * @throws ApiError
   */
  public static undoOrgSecretGroupValue({
    organization,
    name,
    key,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Name of the organization group whose key is restored.
     */
    name: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
  }): CancelablePromise<SecretGroupValueUndoResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/secret-groups/{name}/values/{key}/undo',
      path: {
        'organization': organization,
        'name': name,
        'key': key,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: plan_limit_secret_group_keys`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List your secret syncs.
   * Ongoing syncs from a provider (Doppler) into an app's secrets.
   * Tokens and values are never returned.
   *
   * @returns SecretSyncsResponse The syncs.
   * @throws ApiError
   */
  public static listSecretSyncs(): CancelablePromise<SecretSyncsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/secret-syncs',
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Sync an app's secrets from a Doppler config.
   * Checks the token with one read, saves the sync and applies its first
   * run. With dry_run the plan is returned and nothing is saved. An
   * existing key is skipped and named unless adopt is set.
   *
   * @returns SecretSyncResponse The dry run's plan.
   * @throws ApiError
   */
  public static createSecretSync({
    requestBody,
  }: {
    requestBody: CreateSecretSyncRequest,
  }): CancelablePromise<SecretSyncResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/secret-syncs',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: plan_limit_secret_syncs`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Read a secret sync.
   * The sync's status, last run and the keys it manages.
   * @returns SecretSyncResponse The sync, its status and the keys it manages.
   * @throws ApiError
   */
  public static getSecretSync({
    id,
  }: {
    /**
     * ID of the sync to read or delete.
     */
    id: string,
  }): CancelablePromise<SecretSyncResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/secret-syncs/{id}',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Delete a secret sync.
   * Stops the sync. The keys it managed stay as ordinary secrets.
   * @returns void
   * @throws ApiError
   */
  public static deleteSecretSync({
    id,
  }: {
    /**
     * ID of the sync to read or delete.
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/secret-syncs/{id}',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Run a secret sync now.
   * Reads the source and applies changes now. confirm_removals applies a
   * run held as paused_large_removal once.
   *
   * @returns SecretSyncResponse The sync and the run's plan.
   * @throws ApiError
   */
  public static runSecretSync({
    id,
    requestBody,
  }: {
    /**
     * ID of the sync to run.
     */
    id: string,
    requestBody?: RunSecretSyncRequest,
  }): CancelablePromise<SecretSyncResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/secret-syncs/{id}/run',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Replace a secret sync's provider token.
   * Checks the token with one read, saves it and re-enables a disabled sync.
   * @returns SecretSyncResponse The sync with its new token saved.
   * @throws ApiError
   */
  public static setSecretSyncToken({
    id,
    requestBody,
  }: {
    /**
     * ID of the sync whose token to replace.
     */
    id: string,
    requestBody: SetSecretSyncTokenRequest,
  }): CancelablePromise<SecretSyncResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/secret-syncs/{id}/token',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Stop a secret sync from managing one key.
   * The key keeps its value as an ordinary secret.
   * @returns SecretSyncResponse The sync without the detached key.
   * @throws ApiError
   */
  public static detachSecretSyncKey({
    id,
    requestBody,
  }: {
    /**
     * ID of the sync to detach a key from.
     */
    id: string,
    requestBody: DetachSecretSyncKeyRequest,
  }): CancelablePromise<SecretSyncResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/secret-syncs/{id}/detach',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Replace a Doppler sync's webhook signing secret.
   * Makes a new signing secret and returns the webhook to configure in
   * Doppler. The old secret stops verifying at once. The secret is shown
   * only in this response and the create response.
   *
   * @returns SecretSyncResponse The sync and its webhook.
   * @throws ApiError
   */
  public static rotateSecretSyncWebhook({
    id,
  }: {
    /**
     * ID of the Doppler sync whose webhook secret to replace.
     */
    id: string,
  }): CancelablePromise<SecretSyncResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/secret-syncs/{id}/webhook-secret',
      path: {
        'id': id,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Doppler's change notification for a secret sync.
   * This route does not use a Gregale bearer key. X-Doppler-Signature
   * must be sha256= and the hex HMAC-SHA256 of the raw body under the
   * sync's webhook secret. A verified call only marks the sync due; the
   * next run reads the config through Doppler's API, and the body is
   * never read for values. An unknown sync and a bad signature both
   * answer 401; failures count against a per-IP limit.
   *
   * @returns any The sync is due and runs within a minute.
   * @throws ApiError
   */
  public static receiveSecretSyncWebhook({
    id,
    xDopplerSignature,
    requestBody,
  }: {
    /**
     * ID of the sync Doppler notifies.
     */
    id: string,
    /**
     * sha256= and the hex HMAC-SHA256 of the raw body.
     */
    xDopplerSignature: string,
    requestBody?: Record<string, any>,
  }): CancelablePromise<{
    status: 'due';
  }> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/secret-syncs/{id}/webhook',
      path: {
        'id': id,
      },
      headers: {
        'X-Doppler-Signature': xDopplerSignature,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        413: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List an organization's secret syncs.
   * Ongoing syncs from a provider (Doppler) into an app's secrets.
   * Tokens and values are never returned.
   * On the organization's routes the sync belongs to the organization, and its members with access to the app can use it.
   *
   * @returns SecretSyncsResponse The syncs, on the organization's routes.
   * @throws ApiError
   */
  public static listOrgSecretSyncs({
    organization,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
  }): CancelablePromise<SecretSyncsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/secret-syncs',
      path: {
        'organization': organization,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Sync an app's secrets from a Doppler config (organization).
   * Checks the token with one read, saves the sync and applies its first
   * run. With dry_run the plan is returned and nothing is saved. An
   * existing key is skipped and named unless adopt is set.
   * On the organization's routes the sync belongs to the organization, and its members with access to the app can use it.
   *
   * @returns SecretSyncResponse The dry run's plan, on the organization's routes.
   * @throws ApiError
   */
  public static createOrgSecretSync({
    organization,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    requestBody: CreateSecretSyncRequest,
  }): CancelablePromise<SecretSyncResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/secret-syncs',
      path: {
        'organization': organization,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: plan_limit_secret_syncs`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Read a secret sync (organization).
   * The sync's status, last run and the keys it manages, on the organization's routes.
   * @returns SecretSyncResponse The sync, its status and the keys it manages, on the organization's routes.
   * @throws ApiError
   */
  public static getOrgSecretSync({
    organization,
    id,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * ID of the sync to read or delete, on the organization's routes.
     */
    id: string,
  }): CancelablePromise<SecretSyncResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/secret-syncs/{id}',
      path: {
        'organization': organization,
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Delete a secret sync (organization).
   * Stops the organization's sync. The keys it managed stay as ordinary secrets.
   * @returns void
   * @throws ApiError
   */
  public static deleteOrgSecretSync({
    organization,
    id,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * ID of the sync to read or delete, on the organization's routes.
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{organization}/secret-syncs/{id}',
      path: {
        'organization': organization,
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Run a secret sync now (organization).
   * Reads the source and applies changes now. confirm_removals applies a
   * run held as paused_large_removal once.
   * On the organization's routes the sync belongs to the organization, and its members with access to the app can use it.
   *
   * @returns SecretSyncResponse The sync and the run's plan, on the organization's routes.
   * @throws ApiError
   */
  public static runOrgSecretSync({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * ID of the sync to run, on the organization's routes.
     */
    id: string,
    requestBody?: RunSecretSyncRequest,
  }): CancelablePromise<SecretSyncResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/secret-syncs/{id}/run',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Replace a secret sync's provider token (organization).
   * Checks the token with one read, saves it and re-enables a disabled sync, on the organization's routes.
   * @returns SecretSyncResponse The sync with its new token saved, on the organization's routes.
   * @throws ApiError
   */
  public static setOrgSecretSyncToken({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * ID of the sync whose token to replace, on the organization's routes.
     */
    id: string,
    requestBody: SetSecretSyncTokenRequest,
  }): CancelablePromise<SecretSyncResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/secret-syncs/{id}/token',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Stop a secret sync from managing one key (organization).
   * The key keeps its value as an ordinary secret, on the organization's routes.
   * @returns SecretSyncResponse The sync without the detached key, on the organization's routes.
   * @throws ApiError
   */
  public static detachOrgSecretSyncKey({
    organization,
    id,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * ID of the sync to detach a key from, on the organization's routes.
     */
    id: string,
    requestBody: DetachSecretSyncKeyRequest,
  }): CancelablePromise<SecretSyncResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/secret-syncs/{id}/detach',
      path: {
        'organization': organization,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Replace a Doppler sync's webhook signing secret (organization).
   * Makes a new signing secret and returns the webhook to configure in
   * Doppler. The old secret stops verifying at once. The secret is shown
   * only in this response and the create response.
   * On the organization's routes the sync belongs to the organization, and its members with access to the app can use it.
   *
   * @returns SecretSyncResponse The sync and its webhook, on the organization's routes.
   * @throws ApiError
   */
  public static rotateOrgSecretSyncWebhook({
    organization,
    id,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * ID of the Doppler sync whose webhook secret to replace, on the organization's routes.
     */
    id: string,
  }): CancelablePromise<SecretSyncResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/secret-syncs/{id}/webhook-secret',
      path: {
        'organization': organization,
        'id': id,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List every sealed secret across the caller's account.
   * Replaces the per-app fan-out from `/v1/apps/{slug}/secrets`
   * with one account-scoped read. Each row carries
   * the owning app's `app_id` and `app_slug` so the dashboard
   * can render "foo-app / DATABASE_URL" without a parallel
   * `/v1/apps` round-trip.
   *
   * **Plaintext never appears here** — only the age-sealed
   * envelope (base64). The plaintext value lives transiently in
   * the PUT handler and never crosses the API wire.
   *
   * Cursor: `?before=<slug>|<key>` — the (app_slug, key) pair,
   * pipe-separated. The SQL splits it back via `split_part`.
   * Sort order is (app_slug ASC, key ASC). Default limit 25,
   * max 100 (strict 400 on bad input, matching `/v1/invoices`).
   *
   * @returns ListSecretsForAccountResponse One page of sealed-secret envelopes, ordered by (app_slug ASC, key ASC).
   * @throws ApiError
   */
  public static listSecretsForAccount({
    before,
    limit = 25,
  }: {
    /**
     * Cursor in the form `<slug>|<key>`. Omit for the first page.
     */
    before?: string,
    /**
     * Page size; server clamps to 1..100, returns 400 on bad input.
     */
    limit?: number,
  }): CancelablePromise<ListSecretsForAccountResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/secrets',
      query: {
        'before': before,
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
}
