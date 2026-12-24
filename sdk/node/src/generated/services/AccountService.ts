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
import type { AnonymousSessionRequest } from '../models/AnonymousSessionRequest.js';
import type { AnonymousSessionResponse } from '../models/AnonymousSessionResponse.js';
import type { ApproveBillingRunDraftExportRequest } from '../models/ApproveBillingRunDraftExportRequest.js';
import type { BillingConnectionResponse } from '../models/BillingConnectionResponse.js';
import type { BillingProvider } from '../models/BillingProvider.js';
import type { BillingRunCollectionsResponse } from '../models/BillingRunCollectionsResponse.js';
import type { BillingRunDraftExportReview } from '../models/BillingRunDraftExportReview.js';
import type { BillingRunItemListResponse } from '../models/BillingRunItemListResponse.js';
import type { BillingRunListResponse } from '../models/BillingRunListResponse.js';
import type { BillingRunResponse } from '../models/BillingRunResponse.js';
import type { BillingRunScheduleResponse } from '../models/BillingRunScheduleResponse.js';
import type { BillingRunUsageHold } from '../models/BillingRunUsageHold.js';
import type { CapabilitiesResponse } from '../models/CapabilitiesResponse.js';
import type { ChangePlanRequest } from '../models/ChangePlanRequest.js';
import type { ClaimLinkResponse } from '../models/ClaimLinkResponse.js';
import type { CreateBillingRunRequest } from '../models/CreateBillingRunRequest.js';
import type { DeadLetterEvent } from '../models/DeadLetterEvent.js';
import type { DocsFeedbackReceipt } from '../models/DocsFeedbackReceipt.js';
import type { DocsFeedbackRequest } from '../models/DocsFeedbackRequest.js';
import type { EgressOverageRequest } from '../models/EgressOverageRequest.js';
import type { EgressOverageResponse } from '../models/EgressOverageResponse.js';
import type { LinkBillingRunStripeCustomerRequest } from '../models/LinkBillingRunStripeCustomerRequest.js';
import type { Preview } from '../models/Preview.js';
import type { PreviewList } from '../models/PreviewList.js';
import type { PutBillingConnectionRequest } from '../models/PutBillingConnectionRequest.js';
import type { PutBillingRunScheduleRequest } from '../models/PutBillingRunScheduleRequest.js';
import type { PutDraftBillingRunScheduleRequest } from '../models/PutDraftBillingRunScheduleRequest.js';
import type { PutStripeSetupRequest } from '../models/PutStripeSetupRequest.js';
import type { RaiseOverageCapRequest } from '../models/RaiseOverageCapRequest.js';
import type { SecurityActivityResponse } from '../models/SecurityActivityResponse.js';
import type { SelectedTraceLookupResponse } from '../models/SelectedTraceLookupResponse.js';
import type { SendStripeInvoiceRequest } from '../models/SendStripeInvoiceRequest.js';
import type { SetAccountEgressAllowlistExtraRequest } from '../models/SetAccountEgressAllowlistExtraRequest.js';
import type { SignInMethodsResponse } from '../models/SignInMethodsResponse.js';
import type { StatementInvoiceExportResponse } from '../models/StatementInvoiceExportResponse.js';
import type { StatementInvoiceListResponse } from '../models/StatementInvoiceListResponse.js';
import type { StripeInvoiceSendReview } from '../models/StripeInvoiceSendReview.js';
import type { UpdateAccountBillingInfoRequest } from '../models/UpdateAccountBillingInfoRequest.js';
import type { CancelablePromise } from '../core/CancelablePromise.js';
import { OpenAPI } from '../core/OpenAPI.js';
import { request as __request } from '../core/request.js';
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
   * Count one browser-reported search conversion for the Gregale site.
   * First-party website telemetry. Use the production site origin and omit credentials. Only fixed labels are accepted, with a maximum request size of 256 bytes.
   * @returns void
   * @throws ApiError
   */
  public static recordOrganicConversion({
    requestBody,
  }: {
    requestBody: {
      stage: 'organic_landing' | 'organic_product_click' | 'organic_signup' | 'organic_first_deploy';
      engine: 'google' | 'other' | 'chatgpt' | 'claude' | 'perplexity' | 'gemini' | 'copilot';
      landing: 'home' | 'docker_hosting' | 'railway_alternatives' | 'railway_migration' | 'railway_comparison' | 'postgres_pricing' | 'postgres_docs' | 'mcp_comparison' | 'mcp_hosting' | 'websocket_comparison' | 'realtime_hosting' | 'scale_to_zero' | 'cloud_run_timeout' | 'go_deadline' | 'compatibility' | 'pricing' | 'templates' | 'articles' | 'docs' | 'features' | 'solutions' | 'research' | 'vs' | 'tools' | 'free_backend' | 'discord_hosting' | 'integration_claude_code' | 'integration_chatgpt';
    },
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/analytics/organic',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `Invalid event.`,
        403: `Unexpected origin.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Metrics unavailable.`,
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
   * Deploy without an account; a person claims the app later.
   * For agents working for someone without a Gregale account. Needs no
   * credential. Creates a Free account limited to deploying and reading
   * its apps, and returns its deploy key and a claim link. A person who
   * opens the link and confirms an email address owns the account and
   * its apps; the key then stops working. Unclaimed accounts are deleted
   * after the claim window (72 hours by default). Custom domains,
   * databases, buckets, cron, API keys, organizations and billing answer
   * `claim_required` until the claim. New sessions are limited per
   * network and across the platform (`anonymous_deploys_unavailable`).
   * Answers 404 while the feature is not offered.
   *
   * @returns AnonymousSessionResponse Session created. The key is returned once.
   * @throws ApiError
   */
  public static createAnonymousSession({
    requestBody,
  }: {
    requestBody: AnonymousSessionRequest,
  }): CancelablePromise<AnonymousSessionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/anonymous/sessions',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        404: `code: not_found`,
        429: `Anonymous deploys are not available from this network now, or the platform limit is reached (\`anonymous_deploys_unavailable\`). Sign up and deploy again.`,
      },
    });
  }
  /**
   * Get a fresh claim link for an account deployed without one.
   * Only for the key of an anonymous deploy's account. Returns a new
   * claim link; earlier links stop working.
   *
   * @returns ClaimLinkResponse The new claim link.
   * @throws ApiError
   */
  public static createClaimLink(): CancelablePromise<ClaimLinkResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/claim-link',
      errors: {
        401: `code: unauthorized`,
        409: `The account is a regular account with nothing to claim.`,
        410: `The claim window ended.`,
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
   * Describe the account's key for one billing provider.
   * @returns BillingConnectionResponse The connection; the key itself is never returned.
   * @throws ApiError
   */
  public static getBillingConnection({
    provider,
  }: {
    /**
     * Billing provider statements export to.
     */
    provider: BillingProvider,
  }): CancelablePromise<BillingConnectionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/billing-connections/{provider}',
      path: {
        'provider': provider,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Store or replace the account's key for one billing provider.
   * Checks the key against the provider, then seals it at rest. Stripe
   * takes a restricted key (rk_live_… or rk_test_…) with read and write
   * access to invoices and invoice items; Paddle an API key
   * (pdl_live_apikey_… or pdl_sdbx_apikey_…) with transaction access and
   * read access to customers; Lago
   * an API key and, for the EU region or a self-hosted Lago, api_url. Only
   * the last four characters, the mode and the Lago API URL are ever
   * returned. Pending credit pack purchases prevent Stripe connection changes.
   *
   * @returns BillingConnectionResponse The stored connection.
   * @throws ApiError
   */
  public static putBillingConnection({
    provider,
    requestBody,
  }: {
    /**
     * Billing provider statements export to.
     */
    provider: BillingProvider,
    requestBody: PutBillingConnectionRequest,
  }): CancelablePromise<BillingConnectionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/account/billing-connections/{provider}',
      path: {
        'provider': provider,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `Not a key of this provider, a bad api_url, or the provider rejected the key.`,
        502: `The provider could not be reached (\`billing_provider_unavailable\`).`,
        503: `The provider could not be reached (\`billing_provider_unavailable\`). Sent as 503 by the public edge.`,
      },
    });
  }
  /**
   * Remove the account's key for one billing provider.
   * Pending credit pack purchases prevent removing the Stripe connection.
   * @returns void
   * @throws ApiError
   */
  public static deleteBillingConnection({
    provider,
  }: {
    /**
     * Billing provider statements export to.
     */
    provider: BillingProvider,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/account/billing-connections/{provider}',
      path: {
        'provider': provider,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Connect Stripe or replace the key reviewed in Monetize.
   * Creates a draft-only Stripe connection or rotates the reviewed key in the same mode, preserving existing collection and tax settings.
   * @returns BillingConnectionResponse The stored connection with the key masked.
   * @throws ApiError
   */
  public static putStripeSetup({
    requestBody,
  }: {
    requestBody: PutStripeSetupRequest,
  }): CancelablePromise<BillingConnectionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/account/billing-connections/stripe/setup',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `Stripe rejected the key, its format, or a change of mode.`,
        502: `Stripe could not be reached.`,
        503: `Stripe could not be reached through the public edge.`,
      },
    });
  }
  /**
   * List invoices exported from usage statements, with their payment status.
   * @returns StatementInvoiceListResponse Exported invoices, newest first.
   * @throws ApiError
   */
  public static listStatementInvoices({
    status,
    cursor,
    limit,
  }: {
    /**
     * `unpaid` (draft, open or uncollectible), `overdue` (open and past due), or one payment status.
     */
    status?: 'unpaid' | 'overdue' | 'draft' | 'open' | 'paid' | 'void' | 'uncollectible' | 'deleted',
    /**
     * The `next_cursor` of the previous invoice page.
     */
    cursor?: string,
    /**
     * Invoices to return (1–200, default 50).
     */
    limit?: number,
  }): CancelablePromise<StatementInvoiceListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/statement-invoices',
      query: {
        'status': status,
        'cursor': cursor,
        'limit': limit,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
      },
    });
  }
  /**
   * Check the current Stripe payment status of one exported app consumer invoice.
   * Reads the invoice from Stripe and updates Gregale's recorded balance after verifying the invoice identity and mode.
   * @returns StatementInvoiceExportResponse Invoice export with the verified payment state.
   * @throws ApiError
   */
  public static refreshStripeStatementInvoicePayment({
    statementId,
  }: {
    /**
     * App consumer usage statement linked to the Stripe invoice.
     */
    statementId: string,
  }): CancelablePromise<StatementInvoiceExportResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/statement-invoices/{statement_id}/refresh',
      path: {
        'statement_id': statementId,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `Stripe refused the configured key.`,
        502: `Stripe could not confirm the current balance.`,
      },
    });
  }
  /**
   * Review the live Stripe draft and its manual payment terms.
   * Reads the intended recipient, Stripe amount due, mode and due date before owner approval.
   * @returns StripeInvoiceSendReview Stripe invoice details bound to a review token.
   * @throws ApiError
   */
  public static reviewStripeInvoiceSend({
    statementId,
  }: {
    /**
     * Finalized app consumer statement with a completed Stripe draft export.
     */
    statementId: string,
  }): CancelablePromise<StripeInvoiceSendReview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/statement-invoices/{statement_id}/send',
      path: {
        'statement_id': statementId,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        502: `Stripe was unavailable during the draft review.`,
      },
    });
  }
  /**
   * Issue and send one approved Stripe invoice for manual payment.
   * Revalidates the reviewed terms, finalizes the existing draft and resumes delivery on retry without creating a new invoice.
   * @returns StatementInvoiceExportResponse Same invoice export with its delivery receipt and payment state.
   * @throws ApiError
   */
  public static sendReviewedStripeInvoice({
    statementId,
    requestBody,
  }: {
    /**
     * Finalized app consumer statement with a completed Stripe draft export.
     */
    statementId: string,
    requestBody: SendStripeInvoiceRequest,
  }): CancelablePromise<StatementInvoiceExportResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/statement-invoices/{statement_id}/send',
      path: {
        'statement_id': statementId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `Stripe rejected the reviewed invoice operation.`,
        502: `The provider response was inconclusive. Retry the same reviewed invoice.`,
      },
    });
  }
  /**
   * List the account's month-end billing runs, newest first.
   * @returns BillingRunListResponse Billing runs with their item counts.
   * @throws ApiError
   */
  public static listBillingRuns({
    limit,
  }: {
    /**
     * Runs to return (1–100, default 20).
     */
    limit?: number,
  }): CancelablePromise<BillingRunListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/billing-runs',
      query: {
        'limit': limit,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
      },
    });
  }
  /**
   * Bill one ended month for every customer.
   * Starts a background run for one UTC calendar month that ended at least
   * an hour ago. For every app consumer and platform tenant with billable
   * usage, it drafts the month's statement, holds consumers whose ledger
   * misses requests telemetry saw (`hold_on_gaps`), finalizes it, and with
   * `export` set to stripe, paddle or lago exports each statement to that provider. Usage attributed to a
   * platform tenant is billed on the tenant's statement. One run per
   * account can be queued or running at a time.
   *
   * @returns BillingRunResponse The queued run; poll it or list its items for progress.
   * @throws ApiError
   */
  public static createBillingRun({
    requestBody,
    idempotencyKey,
  }: {
    requestBody: CreateBillingRunRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<BillingRunResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/billing-runs',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        409: `Another run is in progress, or \`export\` names a provider without a connected key.`,
        422: `The month has not ended, or the options are invalid.`,
      },
    });
  }
  /**
   * Get a billing run and how many customers reached each outcome.
   * @returns BillingRunResponse The billing run.
   * @throws ApiError
   */
  public static getBillingRun({
    id,
  }: {
    /**
     * Billing run ID.
     */
    id: string,
  }): CancelablePromise<BillingRunResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/billing-runs/{id}',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * List what a billing run did for each customer.
   * @returns BillingRunItemListResponse One page of the run's items.
   * @throws ApiError
   */
  public static listBillingRunItems({
    id,
    outcome,
    cursor,
    limit,
  }: {
    /**
     * Billing run whose customers are listed.
     */
    id: string,
    /**
     * Only items with this outcome, such as `held` or `failed`.
     */
    outcome?: 'pending' | 'drafted' | 'finalized' | 'exported' | 'up_to_date' | 'held' | 'skipped' | 'failed',
    /**
     * The previous page's `next_cursor`.
     */
    cursor?: string,
    /**
     * Items to return (1–500, default 100).
     */
    limit?: number,
  }): CancelablePromise<BillingRunItemListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/billing-runs/{id}/items',
      path: {
        'id': id,
      },
      query: {
        'outcome': outcome,
        'cursor': cursor,
        'limit': limit,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Read recorded Stripe payment totals for a completed draft billing run.
   * @returns BillingRunCollectionsResponse Whole-run totals split by currency and Stripe mode.
   * @throws ApiError
   */
  public static getBillingRunCollections({
    id,
  }: {
    /**
     * Completed draft billing run whose invoice payments are summarized.
     */
    id: string,
  }): CancelablePromise<BillingRunCollectionsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/billing-runs/{id}/collections',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Review Stripe draft export eligibility for one page of a completed run.
   * Reads the original run items and checks the current statements and connection without calling Stripe.
   * @returns BillingRunDraftExportReview Draft eligibility, amounts after credits and the Stripe connection version.
   * @throws ApiError
   */
  public static reviewBillingRunDraftExports({
    id,
    cursor,
  }: {
    /**
     * Completed draft billing run.
     */
    id: string,
    /**
     * The previous review page's next_cursor.
     */
    cursor?: string,
  }): CancelablePromise<BillingRunDraftExportReview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/billing-runs/{id}/draft-exports',
      path: {
        'id': id,
      },
      query: {
        'cursor': cursor,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Finalize a reviewed usage statement and export a Stripe draft.
   * Rechecks the run item, revision, customer, Stripe connection and amount due after credits.
   * The approval applies to one item of the selection. A retry resumes or returns the same export.
   *
   * @returns StatementInvoiceExportResponse The receipt for the approved run item and its Stripe draft.
   * @throws ApiError
   */
  public static approveBillingRunDraftExport({
    id,
    requestBody,
  }: {
    /**
     * Completed draft billing run.
     */
    id: string,
    requestBody: ApproveBillingRunDraftExportRequest,
  }): CancelablePromise<StatementInvoiceExportResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/billing-runs/{id}/draft-exports',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `Stripe refused the draft.`,
        502: `The provider request failed. Retry resumes the export.`,
      },
    });
  }
  /**
   * Link a Stripe customer from a blocked draft review row.
   * Verifies a customer in the reviewed Stripe account and mode and saves it for future draft reviews.
   * @returns void
   * @throws ApiError
   */
  public static linkBillingRunStripeCustomer({
    id,
    consumerId,
    requestBody,
  }: {
    /**
     * Completed draft run containing the blocked statement.
     */
    id: string,
    /**
     * API consumer whose Stripe billing customer is missing.
     */
    consumerId: string,
    requestBody: LinkBillingRunStripeCustomerRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/account/billing-runs/{id}/draft-exports/{consumer_id}/stripe-customer',
      path: {
        'id': id,
        'consumer_id': consumerId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `The Stripe customer is unavailable with the connected credential.`,
        502: `Stripe could not verify the account or customer for this link.`,
      },
    });
  }
  /**
   * Read the captured evidence for a billing run usage hold.
   * Compares the recorded minimum with the current billing ledger for each affected UTC hour.
   * @returns BillingRunUsageHold Captured gap hours and the run item's current status.
   * @throws ApiError
   */
  public static getBillingRunUsageHold({
    id,
    consumerId,
  }: {
    /**
     * Completed draft billing run with recorded usage holds.
     */
    id: string,
    /**
     * App consumer held for a request telemetry gap.
     */
    consumerId: string,
  }): CancelablePromise<BillingRunUsageHold> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/billing-runs/{id}/usage-holds/{consumer_id}',
      path: {
        'id': id,
        'consumer_id': consumerId,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Recheck usage for a single held app consumer.
   * Preserves observed gaps and refreshes the customer's draft once the billing ledger covers every recorded hour.
   * @returns BillingRunUsageHold Updated gap evidence and either the held item or its recovered draft.
   * @throws ApiError
   */
  public static recheckBillingRunUsageHold({
    id,
    consumerId,
  }: {
    /**
     * Completed draft billing run with recorded usage holds.
     */
    id: string,
    /**
     * App consumer held for a request telemetry gap.
     */
    consumerId: string,
  }): CancelablePromise<BillingRunUsageHold> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/billing-runs/{id}/usage-holds/{consumer_id}',
      path: {
        'id': id,
        'consumer_id': consumerId,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Get the account's monthly billing run schedule.
   * @returns BillingRunScheduleResponse The schedule and when it next starts a run.
   * @throws ApiError
   */
  public static getBillingRunSchedule(): CancelablePromise<BillingRunScheduleResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/billing-run-schedule',
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Start a billing run automatically after each month ends.
   * A new schedule starts with the current month: its run starts
   * `delay_hours` after the month ends. Replacing a schedule keeps its
   * next month. If a run is already in progress, the scheduled run
   * starts once it completes.
   *
   * @returns BillingRunScheduleResponse The saved schedule.
   * @throws ApiError
   */
  public static putBillingRunSchedule({
    requestBody,
  }: {
    requestBody: PutBillingRunScheduleRequest,
  }): CancelablePromise<BillingRunScheduleResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/account/billing-run-schedule',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        409: `\`export\` names a provider without a connected key.`,
        422: `Invalid schedule options or delay.`,
      },
    });
  }
  /**
   * Stop scheduled billing runs; a run already started continues.
   * @returns void
   * @throws ApiError
   */
  public static deleteBillingRunSchedule(): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/account/billing-run-schedule',
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Create a draft-only monthly schedule or change its delay.
   * Creates the schedule only if absent, or adjusts the reviewed version while preserving the next month and billing options.
   * @returns BillingRunScheduleResponse The saved draft schedule.
   * @throws ApiError
   */
  public static putDraftBillingRunSchedule({
    requestBody,
  }: {
    requestBody: PutDraftBillingRunScheduleRequest,
  }): CancelablePromise<BillingRunScheduleResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/account/billing-run-schedule/draft',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `The delay is outside the supported range.`,
      },
    });
  }
  /**
   * Disable the reviewed draft-only schedule.
   * Removes the matching draft schedule. Any billing run already started continues.
   * @returns void
   * @throws ApiError
   */
  public static deleteDraftBillingRunSchedule({
    expectedUpdatedAt,
  }: {
    /**
     * The reviewed schedule version as returned in updated_at.
     */
    expectedUpdatedAt: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/account/billing-run-schedule/draft',
      query: {
        'expected_updated_at': expectedUpdatedAt,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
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
