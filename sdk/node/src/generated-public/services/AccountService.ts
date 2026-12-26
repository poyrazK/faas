/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AccountDeadLetterEventsResponse } from '../models/AccountDeadLetterEventsResponse.js';
import type { AccountDeadLetterPurgeResponse } from '../models/AccountDeadLetterPurgeResponse.js';
import type { AccountDeadLetterReplayAllResponse } from '../models/AccountDeadLetterReplayAllResponse.js';
import type { AccountDeletionResponse } from '../models/AccountDeletionResponse.js';
import type { AccountEgressAllowlistExtraResponse } from '../models/AccountEgressAllowlistExtraResponse.js';
import type { AccountEmailChangeRequest } from '../models/AccountEmailChangeRequest.js';
import type { AccountExportResponse } from '../models/AccountExportResponse.js';
import type { AccountHealth } from '../models/AccountHealth.js';
import type { AccountOverageCapResponse } from '../models/AccountOverageCapResponse.js';
import type { AccountProfileUpdate } from '../models/AccountProfileUpdate.js';
import type { AccountRateLimitsResponse } from '../models/AccountRateLimitsResponse.js';
import type { AccountResponse } from '../models/AccountResponse.js';
import type { AccountSLOResponse } from '../models/AccountSLOResponse.js';
import type { AccountTraceLookupResponse } from '../models/AccountTraceLookupResponse.js';
import type { CapabilitiesResponse } from '../models/CapabilitiesResponse.js';
import type { ChangePlanRequest } from '../models/ChangePlanRequest.js';
import type { DeadLetterEvent } from '../models/DeadLetterEvent.js';
import type { DocsFeedbackReceipt } from '../models/DocsFeedbackReceipt.js';
import type { DocsFeedbackRequest } from '../models/DocsFeedbackRequest.js';
import type { EgressOverageRequest } from '../models/EgressOverageRequest.js';
import type { EgressOverageResponse } from '../models/EgressOverageResponse.js';
import type { Preview } from '../models/Preview.js';
import type { PreviewList } from '../models/PreviewList.js';
import type { RaiseOverageCapRequest } from '../models/RaiseOverageCapRequest.js';
import type { SecurityActivityResponse } from '../models/SecurityActivityResponse.js';
import type { SelectedTraceLookupResponse } from '../models/SelectedTraceLookupResponse.js';
import type { SetAccountEgressAllowlistExtraRequest } from '../models/SetAccountEgressAllowlistExtraRequest.js';
import type { SignInMethodsResponse } from '../models/SignInMethodsResponse.js';
import type { UpdateAccountBillingInfoRequest } from '../models/UpdateAccountBillingInfoRequest.js';
import type { CancelablePromise } from '../../generated/core/CancelablePromise.js';
import { OpenAPI } from '../../generated/core/OpenAPI.js';
import { request as __request } from '../../generated/core/request.js';
export class AccountService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * Return feature maturity and plan availability.
   * Returns the canonical, account-scoped capability registry. `maturity`
   * describes the product lifecycle state; `plans` lists entitled plans
   * and `enabled` resolves that list for the caller. The registry is read-only and
   * is suitable for CLIs, dashboards, and deployment preflight checks.
   *
   * @returns CapabilitiesResponse Customer-visible capability registry.
   * @throws ApiError
   */
  public static getCapabilities(): CancelablePromise<CapabilitiesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/capabilities',
      errors: {
        401: `code: unauthorized`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Capability registry unavailable; retry with backoff.`,
      },
    });
  }
  /**
   * Report a problem with a docs page.
   * Tells Gregale that a page of the customer docs is wrong, unclear or
   * incomplete. Do not send secrets, personal data or private code. An
   * account can send 20 reports in 24 hours; reports are kept 180 days.
   *
   * @returns DocsFeedbackReceipt The report was stored.
   * @throws ApiError
   */
  public static submitDocsFeedback({
    requestBody,
  }: {
    requestBody: DocsFeedbackRequest,
  }): CancelablePromise<DocsFeedbackReceipt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/docs/feedback',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        429: `code: docs_feedback_limit — the account sent its 20 reports for the last 24 hours; or the general request rate limit.`,
      },
    });
  }
  /**
   * Whoami.
   * Returns the calling account, its plan, and quota limits.
   * @returns AccountResponse The calling account: id, plan, limits snapshot, current-month usage, and total app count.
   * @throws ApiError
   */
  public static getAccount(): CancelablePromise<AccountResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account',
      errors: {
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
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
   * Stage account deletion (30-day grace).
   * Stages deletion. The account becomes `deleted_pending` for 30 days
   * during which the customer can call `POST /v1/account/restore`. After
   * the grace period, all rows are GC'd.
   * An account serving as an organization's billing contact while it has
   * a billing customer must move that contact first (409
   * `billing_contact_member`). If the billing-contact check cannot
   * complete, returns retryable 503 without staging deletion.
   *
   * @returns AccountDeletionResponse Staged.
   * @throws ApiError
   */
  public static deleteAccount({
    idempotencyKey,
  }: {
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<AccountDeletionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/account',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      errors: {
        401: `code: unauthorized`,
        409: `code: account_deletion_confirm_required | account_deletion_pending | account_not_restorable`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Set the account display name.
   * Sets the optional display name shown to org members and in the
   * dashboard. Leading and trailing spaces are removed; an empty string
   * clears it. At most 80 characters, no control characters.
   *
   * @returns AccountProfileUpdate Saved.
   * @throws ApiError
   */
  public static updateAccountProfile({
    requestBody,
  }: {
    requestBody: AccountProfileUpdate,
  }): CancelablePromise<AccountProfileUpdate> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/account',
      body: requestBody,
      mediaType: 'application/json',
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
  /**
   * Start a sign-in email change.
   * Browser sessions only; an API key gets 403. Accounts with two-factor
   * authentication need a recent authenticator verification
   * (`step_up_required` otherwise); accounts with a password send
   * `current_password`. A single-use link valid for 1 hour is emailed to
   * the new address; opening it and confirming moves the account and
   * signs out every browser. The previous address gets a notice. A new
   * address that already belongs to an account gets the same response
   * and no email. CSRF: action `account_email_change`.
   *
   * @returns any Confirmation sent to the new address.
   * @throws ApiError
   */
  public static requestAccountEmailChange({
    requestBody,
  }: {
    requestBody: AccountEmailChangeRequest,
  }): CancelablePromise<{
    status: 'confirmation_sent';
    email: string;
  }> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/email',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `An API key was used, a recent authenticator verification is required (\`step_up_required\`), or, on an account with neither a password nor an authenticator, the browser session signed in more than 15 minutes ago (\`recent_sign_in_required\`): sign in again.`,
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
   * List the ways to sign in to the account.
   * Whether a password and two-factor authentication are set, and the linked Google or GitHub identities.
   * @returns SignInMethodsResponse Sign-in methods.
   * @throws ApiError
   */
  public static listAccountSignInMethods(): CancelablePromise<SignInMethodsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/sign-in-methods',
      errors: {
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
  /**
   * List the account's sign-ins and security changes.
   * Sign-ins, API keys and CLI sign-ins, password, email, two-factor
   * and sign-in method changes of the last 90 days, newest first, at
   * most 100. Each event carries a fixed summary, and the client address
   * and sign-in method when they were recorded. Needs a full-access
   * credential.
   *
   * @returns SecurityActivityResponse Security events, newest first.
   * @throws ApiError
   */
  public static getAccountSecurityActivity(): CancelablePromise<SecurityActivityResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/security-activity',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
   * Remove a linked Google or GitHub sign-in.
   * Browser sessions need a recent authenticator verification when
   * two-factor authentication is on. Refused with 409 when it is the
   * last way to sign in; set a password or link another provider first.
   * The provider stays removed: signing in with it no longer links it by
   * matching email, until it is linked again from a browser signed in to
   * the account. CSRF: action `sign_in_method_unlink` (browser sessions
   * only; API keys need no token).
   *
   * @returns void
   * @throws ApiError
   */
  public static unlinkAccountSignInMethod({
    provider,
  }: {
    /**
     * Linked sign-in provider to remove.
     */
    provider: 'google' | 'github',
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/account/sign-in-methods/{provider}',
      path: {
        'provider': provider,
      },
      errors: {
        401: `code: unauthorized`,
        403: `A recent authenticator verification is required (\`step_up_required\`), or, without an authenticator, the browser session signed in more than 15 minutes ago (\`recent_sign_in_required\`): sign in again.`,
        404: `The provider is not linked to this account.`,
        409: `The provider is the last way to sign in.`,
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
   * List dead-letter events for the account.
   * @returns AccountDeadLetterEventsResponse Account-wide unified dead-letter events, newest first.
   * @throws ApiError
   */
  public static listAccountDeadLetterEvents({
    limit = 20,
    before,
  }: {
    /**
     * Maximum number of rows to return; capped at 200.
     */
    limit?: number,
    /**
     * Cursor — the last id from the previous page (omit for the first page).
     */
    before?: string,
  }): CancelablePromise<AccountDeadLetterEventsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/dlq',
      query: {
        'limit': limit,
        'before': before,
      },
      errors: {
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
  /**
   * Purge dead-letter events from the account ledger.
   * @returns AccountDeadLetterPurgeResponse Number of account-wide ledger events purged.
   * @throws ApiError
   */
  public static purgeAccountDeadLetterEvents({
    limit = 20,
    idempotencyKey,
  }: {
    /**
     * Maximum number of rows to return; capped at 200.
     */
    limit?: number,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<AccountDeadLetterPurgeResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/account/dlq',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      query: {
        'limit': limit,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
  /**
   * Replay pending dead-letter events for the account.
   * @returns AccountDeadLetterReplayAllResponse Number of account-wide events accepted for replay.
   * @throws ApiError
   */
  public static replayAllAccountDeadLetterEvents({
    limit = 20,
    idempotencyKey,
  }: {
    /**
     * Maximum number of rows to return; capped at 200.
     */
    limit?: number,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<AccountDeadLetterReplayAllResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/dlq:replay_all',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      query: {
        'limit': limit,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
  /**
   * Get one dead-letter event for the account.
   * @returns DeadLetterEvent The account-owned dead-letter event.
   * @throws ApiError
   */
  public static getAccountDeadLetterEvent({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<DeadLetterEvent> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/dlq/{id}',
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
   * Purge one account-owned dead-letter event.
   * @returns void
   * @throws ApiError
   */
  public static deleteAccountDeadLetterEvent({
    id,
    idempotencyKey,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/account/dlq/{id}',
      path: {
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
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
   * Replay one account-owned dead-letter event atomically.
   * An event_route entry (a routing failure whose receipt was pruned) has
   * nothing to redrive and answers 409 dead_letter_not_replayable.
   *
   * @returns DeadLetterEvent Account dead-letter replay accepted.
   * @throws ApiError
   */
  public static replayAccountDeadLetterEvent({
    id,
    idempotencyKey,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<DeadLetterEvent> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/dlq/{id}/replay',
      path: {
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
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
   * Read the account's current deploy rate window.
   * Returns the durable account-wide deploy count, plan limit, remaining admissions, and fixed-window reset time.
   * @returns AccountRateLimitsResponse Current account rate limits.
   * @throws ApiError
   */
  public static getAccountRateLimits(): CancelablePromise<AccountRateLimitsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/rate-limits',
      errors: {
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
  /**
   * Look up trace metadata for explicitly selected app IDs.
   * Requires one to five distinct canonical app IDs owned by the authenticated
   * account. Both request and invocation SQL queries filter account and selected
   * app IDs before ordering and limiting. No account-wide fallback, log reads,
   * spans, payloads, arbitrary headers or queue names. Request metadata is
   * oldest-first within plan telemetry retention; durable invocation lifecycle
   * history has an independent oldest-first bound and no request-window filter.
   * Returns per-source status and truncation, including empty or unavailable
   * sources. No pagination, automatic follow-up or causal-edge inference.
   *
   * @returns SelectedTraceLookupResponse Selected-app metadata, including explicit per-source partial or empty results.
   * @throws ApiError
   */
  public static getSelectedAppTrace({
    traceId,
    appId,
    limit = 10,
  }: {
    /**
     * Exact nonzero W3C trace identifier.
     */
    traceId: string,
    /**
     * Explicit app IDs, repeated as app_id parameters. All must belong to the account; an empty selection never widens to the account.
     */
    appId: Array<string>,
    /**
     * Independent oldest-first row limit for each source, after app filtering. A one-row sentinel detects truncation.
     */
    limit?: number,
  }): CancelablePromise<SelectedTraceLookupResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/traces/{trace_id}/selected-apps',
      path: {
        'trace_id': traceId,
      },
      query: {
        'app_id': appId,
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Look up one distributed trace across the account.
   * Returns retained request telemetry, bounded span evidence, and
   * durable invocation lifecycle rows linked by the platform trace id. Request
   * payloads and arbitrary invocation headers are never returned.
   *
   * @returns AccountTraceLookupResponse Account-scoped trace correlation result.
   * @throws ApiError
   */
  public static getAccountTrace({
    traceId,
    limit = 100,
  }: {
    /**
     * Canonical 32-character lowercase W3C trace identifier.
     */
    traceId: string,
    /**
     * Maximum durable invocation rows to include in the lookup.
     */
    limit?: number,
  }): CancelablePromise<AccountTraceLookupResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/traces/{trace_id}',
      path: {
        'trace_id': traceId,
      },
      query: {
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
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
   * Change billing plan after provider confirmation.
   * Switch the account between `free`, `hobby`, `pro`, and `scale`. The
   * local account moves to a paid tier only after the configured billing
   * provider confirms payment. If a new subscription is required, the
   * `payment_required` response includes `checkout_url`. An existing
   * subscription changes in place: an upgrade is charged the prorated
   * difference now and answers 202 until the provider confirms it; a
   * declined charge answers 402 with `billing_portal_url` to update the
   * payment method, and the plan stays. A downgrade answers 202 and takes
   * effect at the end of the billing period. A billing email that already
   * pays for another account or organization answers 409
   * `billing_email_in_use`.
   *
   * The optional `salesperson_code` requires a verified browser session and
   * applies only before the first paid personal-account purchase. Invalid or
   * unavailable codes return 400; an existing different referral or prior
   * paid purchase returns 409. A saved referral survives checkout retries
   * and provider failures. Only a confirmed invoice payment earns credit.
   *
   * Asking for the plan the account already pays for keeps its
   * subscription: a scheduled cancellation or downgrade is undone and the
   * 200 carries `plan_change_status: scheduled_change_undone`. A
   * subscription scheduled to end changes no plan, so an upgrade or
   * downgrade then answers 409 `billing_subscription_ending` until it is
   * kept. An upgrade whose charge the bank asks to confirm (3-D Secure)
   * answers 402 `payment_authentication_required` with
   * `billing_portal_url`; nothing is charged and the plan stays.
   *
   * @returns AccountResponse The updated account profile after the plan change.
   * @throws ApiError
   */
  public static changePlan({
    requestBody,
  }: {
    /**
     * Plan change payload.
     */
    requestBody: ChangePlanRequest,
  }): CancelablePromise<AccountResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/account/plan',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: email_verification_required — verify the account email before deploying code or changing billing settings.`,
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
   * Update the account's invoice billing identity.
   * Updates the legal business name, billing address, and tax identifier
   * used for future provider-issued invoices. Omitted fields are kept;
   * an explicitly empty string clears a field. The audit event records
   * only changed field names, never the submitted values.
   *
   * @returns AccountResponse Updated account profile.
   * @throws ApiError
   */
  public static updateAccountBillingInfo({
    requestBody,
    idempotencyKey,
  }: {
    requestBody: UpdateAccountBillingInfoRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<AccountResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/account/billing',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
   * Account-wide SLO rollup.
   * Flat scalar SLO rollup for the authenticated account. The
   * same wire shape as the per-app endpoint without the
   * `app_id` / `app_slug` fields — the rollup is sum-based
   * across every app the account owns. `instance_hours` and
   * `gb_hours` are summed from `usage_minutes` over the
   * window; the per-app equivalent is the explicit
   * `/v1/apps/{slug}/slo` endpoint.
   *
   * `window` is the same closed vocabulary as the per-app
   * endpoint: `1h` | `24h` (default) | `7d`. Auth chain:
   * `usage:read` scope + MFA. The SLO rollup is a Hobby+
   * observability surface; Free accounts receive 402.
   *
   * On Prometheus failure the endpoint returns 200 with
   * zeroed fields and `source: "degraded: <reason>"`. When
   * Postgres is down but the PromQL pass succeeded, only
   * `instance_hours` / `gb_hours` are zeroed and `source` is
   * `"degraded: postgres unavailable"`.
   *
   * @returns AccountSLOResponse The account-wide SLO rollup.
   * @throws ApiError
   */
  public static getAccountSlo({
    window = '24h',
  }: {
    /**
     * Window for the account-wide SLO rollup. Default `24h`.
     */
    window?: '1h' | '24h' | '7d',
  }): CancelablePromise<AccountSLOResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/slo',
      query: {
        'window': window,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_per_app_metrics_not_allowed — the account plan does not include per-app metrics or wake narratives; upgrade to Hobby or above.`,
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
   * Account health.
   * Returns what may stop the calling account from working: restrictions
   * such as a suspension, failed payment or unverified email with the
   * next step, failed deployments from the last 7 days, custom domains
   * that are not serving, and API requests refused in the last 24 hours
   * with their problem codes and request ids. Internal review details are
   * never included. Available to suspended and past-due accounts.
   *
   * @returns AccountHealth The account health checks.
   * @throws ApiError
   */
  public static getAccountHealth(): CancelablePromise<AccountHealth> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/health',
      errors: {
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
  /**
   * Export full account data (GDPR).
   * Returns a JSON bundle containing every resource the account owns
   * (apps, deployments, builds, instances, usage, domains, crons, API
   * keys, app secrets) plus the GDPR audit trail. Available to
   * `deleted_pending` accounts so the customer can take a final export
   * during the 30-day grace window.
   *
   * @returns AccountExportResponse A bundled JSON document: the account itself plus every owned app, deployment, build, instance, usage record, domain, cron, API key, sealed-secret envelope, and the audit trail.
   * @throws ApiError
   */
  public static exportAccount({
    includeSecrets = true,
  }: {
    /**
     * If true (default), include the sealed-secret envelopes.
     */
    includeSecrets?: boolean,
  }): CancelablePromise<AccountExportResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/export',
      query: {
        'include_secrets': includeSecrets,
      },
      errors: {
        401: `code: unauthorized`,
      },
    });
  }
  /**
   * Restore a `deleted_pending` account.
   * Cancels a staged deletion and emails the account. Needs a full-access (`admin`) key or a browser session, and two-factor authentication when it is required. Returns 409 `account_not_restorable` if the 30-day grace has elapsed.
   * @returns AccountResponse Restored.
   * @throws ApiError
   */
  public static restoreAccount(): CancelablePromise<AccountResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/restore',
      errors: {
        401: `code: unauthorized`,
        409: `code: account_deletion_confirm_required | account_deletion_pending | account_not_restorable`,
      },
    });
  }
  /**
   * Read the account's monthly overage cap.
   * Returns integer cents, zero when no overage is allowed, or null when no cap is set.
   * @returns AccountOverageCapResponse The saved monthly overage cap.
   * @throws ApiError
   */
  public static getOverageCap(): CancelablePromise<AccountOverageCapResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/overage-cap',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        500: `Could not read the saved cap.`,
      },
    });
  }
  /**
   * Set or clear the account's spend cap.
   * Sets accounts.overage_cap_cents in integer cents. Body shape:
   *
   * {"overage_cap_cents": <int|null>}
   *
   * Pass `null` (or omit the field) to clear the cap (NULL).
   * Pass 0 to set "no overage allowed." Passing a positive integer
   * sets the monthly ceiling. The migration CHECK constraint pins
   * `overage_cap_cents IS NULL OR overage_cap_cents >= 0`; a
   * negative value is rejected at the API validator before the
   * store ever sees it, returning 400 `validation_failed`.
   *
   * Once current-month overage meets/exceeds the cap, the scheduler refuses
   * new wakes with `code: admission_refused` (HTTP 402). The cap is
   * account-self-scoped (admin scope required; a dashboard session also
   * needs a step-up within the last 5 minutes) and the response
   * is the post-update account state. Audit row
   * `overage.cap_changed` is emitted on every successful call.
   *
   * @returns AccountResponse The updated account.
   * @throws ApiError
   */
  public static raiseOverageCap({
    requestBody,
    idempotencyKey,
  }: {
    requestBody: RaiseOverageCapRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<AccountResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/overage-cap',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
      },
    });
  }
  /**
   * Read the account's egress overage election.
   * Without the election every plan stops at its monthly egress allowance:
   * the account's apps are parked (`quota_exceeded_egress`) until the month
   * ends or the plan grows. With it, egress above the allowance is billed as
   * overage, within the spend cap, while egress billing is live
   * (`billing: live`); while `billing` is `off` the allowance still holds.
   *
   * @returns EgressOverageResponse The account's election.
   * @throws ApiError
   */
  public static getEgressOverage(): CancelablePromise<EgressOverageResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/egress-overage',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
      },
    });
  }
  /**
   * Turn the account's egress overage election on or off.
   * `{"enabled": true|false}`. Requires admin scope and MFA; a dashboard
   * session also needs a step-up within the last 5 minutes. Turning it on
   * needs a paid plan (HTTP 402 `plan_egress_overage_not_allowed`); turning
   * it off is always allowed. Egress already sent while the election was on
   * is still billed. Audit row `egress_overage.changed` records each change.
   *
   * @returns EgressOverageResponse The election after the change.
   * @throws ApiError
   */
  public static setEgressOverage({
    requestBody,
    idempotencyKey,
  }: {
    requestBody: EgressOverageRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<EgressOverageResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/account/egress-overage',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_egress_overage_not_allowed — the plan stops at its egress allowance; upgrade to a paid plan.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
      },
    });
  }
  /**
   * List the platform previews you can join.
   * Self-serve platform previews: the previews an
   * operator opened to self-serve, plus any you joined that have since
   * closed, so you can still leave them. `eligible` says whether your plan
   * may join; `enabled` whether the preview is on for you now, for any
   * reason.
   *
   * @returns PreviewList The previews.
   * @throws ApiError
   */
  public static listPreviews(): CancelablePromise<PreviewList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/previews',
      errors: {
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
  /**
   * Join a platform preview.
   * Opts your account in. Joining twice changes nothing. A preview never
   * grants a plan entitlement, and an operator can still exclude an
   * account.
   *
   * @returns Preview The preview after joining.
   * @throws ApiError
   */
  public static joinPreview({
    key,
  }: {
    /**
     * Platform preview key, as GET /v1/previews lists it.
     */
    key: string,
  }): CancelablePromise<Preview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/previews/{key}',
      path: {
        'key': key,
      },
      errors: {
        401: `code: unauthorized`,
        403: `\`preview_plan_not_eligible\`: your plan cannot join this preview.`,
        404: `\`preview_not_offered\`: not a preview open to self-serve.`,
        409: `\`preview_full\` (with limit and observed) or a concurrent change.`,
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
   * Leave a platform preview.
   * Removes your account's opt-in. Leaving is always allowed, even after the preview closed; leaving one you never joined changes nothing.
   * @returns Preview The preview after leaving.
   * @throws ApiError
   */
  public static leavePreview({
    key,
  }: {
    /**
     * Platform preview key, as GET /v1/previews lists it.
     */
    key: string,
  }): CancelablePromise<Preview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/previews/{key}',
      path: {
        'key': key,
      },
      errors: {
        401: `code: unauthorized`,
        404: `\`preview_not_offered\`: not a platform preview.`,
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
   * Read the per-account egress allowlist extra budget.
   * Returns the per-account additive budget on top of the
   * plan's `apps.egress_allowlist` cap. The plan cap (Pro 16 / Scale 64) is
   * authoritative for the default case; the additive budget
   * lets admins raise one account's effective cap without
   * changing the plan default for everyone. `extra=0`
   * means "no override" — the plan cap is authoritative.
   *
   * Admin scope is required.
   *
   * @returns AccountEgressAllowlistExtraResponse Current extra + plan cap + global max extra.
   * @throws ApiError
   */
  public static getAccountEgressAllowlistExtra(): CancelablePromise<AccountEgressAllowlistExtraResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/egress_allowlist_extra',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
   * Set the per-account egress allowlist extra budget.
   * Writes the per-account additive budget. `extra=0` clears
   * the override (the plan cap is authoritative again);
   * negative values or values above `max_extra` (1024) are
   * rejected with `account_egress_allowlist_extra_out_of_range`.
   * The PATCH emits an `account.egress_allowlist_extra_set`
   * audit row carrying `old_extra`, `new_extra`, `plan_cap`,
   * and `max_extra` so the dashboard can render the toggle
   * history.
   *
   * Admin scope + MFA are required.
   *
   * @returns AccountEgressAllowlistExtraResponse Override applied; the body echoes the new value.
   * @throws ApiError
   */
  public static setAccountEgressAllowlistExtra({
    requestBody,
  }: {
    requestBody: SetAccountEgressAllowlistExtraRequest,
  }): CancelablePromise<AccountEgressAllowlistExtraResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/account/egress_allowlist_extra',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `Invalid body (e.g. extra < 0 or extra > max_extra).`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
