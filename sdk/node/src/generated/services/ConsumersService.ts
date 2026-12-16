/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { APIConsumerBillingPolicyResponse } from '../models/APIConsumerBillingPolicyResponse.js';
import type { APIConsumerBillingProgressResponse } from '../models/APIConsumerBillingProgressResponse.js';
import type { APIConsumerCreditListResponse } from '../models/APIConsumerCreditListResponse.js';
import type { APIConsumerCreditResponse } from '../models/APIConsumerCreditResponse.js';
import type { APIConsumerListResponse } from '../models/APIConsumerListResponse.js';
import type { APIConsumerOverdueHoldListResponse } from '../models/APIConsumerOverdueHoldListResponse.js';
import type { APIConsumerPlanAssignmentListResponse } from '../models/APIConsumerPlanAssignmentListResponse.js';
import type { APIConsumerPlanAssignmentResponse } from '../models/APIConsumerPlanAssignmentResponse.js';
import type { APIConsumerPlanListResponse } from '../models/APIConsumerPlanListResponse.js';
import type { APIConsumerPlanResponse } from '../models/APIConsumerPlanResponse.js';
import type { APIConsumerRateCardListResponse } from '../models/APIConsumerRateCardListResponse.js';
import type { APIConsumerRateCardResponse } from '../models/APIConsumerRateCardResponse.js';
import type { APIConsumerResponse } from '../models/APIConsumerResponse.js';
import type { APIConsumerSpendCapResponse } from '../models/APIConsumerSpendCapResponse.js';
import type { APIConsumerTrialResponse } from '../models/APIConsumerTrialResponse.js';
import type { APIConsumerUsageAlertListResponse } from '../models/APIConsumerUsageAlertListResponse.js';
import type { APIConsumerUsageCompletenessResponse } from '../models/APIConsumerUsageCompletenessResponse.js';
import type { APIConsumerUsageQuoteResponse } from '../models/APIConsumerUsageQuoteResponse.js';
import type { APIConsumerUsageResponse } from '../models/APIConsumerUsageResponse.js';
import type { APIConsumerUsageStatementHandoffResponse } from '../models/APIConsumerUsageStatementHandoffResponse.js';
import type { APIConsumerUsageStatementListResponse } from '../models/APIConsumerUsageStatementListResponse.js';
import type { APIConsumerUsageStatementResponse } from '../models/APIConsumerUsageStatementResponse.js';
import type { APIMonetizationFunnelResponse } from '../models/APIMonetizationFunnelResponse.js';
import type { AssignAPIConsumerPlanRequest } from '../models/AssignAPIConsumerPlanRequest.js';
import type { ChangeConsumerBillingPlanRequest } from '../models/ChangeConsumerBillingPlanRequest.js';
import type { ClaimAPIConsumerUsageStatementRequest } from '../models/ClaimAPIConsumerUsageStatementRequest.js';
import type { CompleteConsumerSignupRequest } from '../models/CompleteConsumerSignupRequest.js';
import type { CompleteConsumerSignupResponse } from '../models/CompleteConsumerSignupResponse.js';
import type { CompleteConsumerUpgradeRequest } from '../models/CompleteConsumerUpgradeRequest.js';
import type { ConsumerBillingCloseResponse } from '../models/ConsumerBillingCloseResponse.js';
import type { ConsumerBillingPlanChangeResponse } from '../models/ConsumerBillingPlanChangeResponse.js';
import type { ConsumerBillingPlansResponse } from '../models/ConsumerBillingPlansResponse.js';
import type { ConsumerBillingPortalResponse } from '../models/ConsumerBillingPortalResponse.js';
import type { ConsumerBillingStatementsResponse } from '../models/ConsumerBillingStatementsResponse.js';
import type { ConsumerBillingSummaryResponse } from '../models/ConsumerBillingSummaryResponse.js';
import type { ConsumerBillingUsageResponse } from '../models/ConsumerBillingUsageResponse.js';
import type { ConsumerCredentialField } from '../models/ConsumerCredentialField.js';
import type { ConsumerCredentialFieldsResponse } from '../models/ConsumerCredentialFieldsResponse.js';
import type { ConsumerCredentialsResponse } from '../models/ConsumerCredentialsResponse.js';
import type { ConsumerCreditPackSettings } from '../models/ConsumerCreditPackSettings.js';
import type { ConsumerCreditPacksResponse } from '../models/ConsumerCreditPacksResponse.js';
import type { ConsumerCreditPurchaseResponse } from '../models/ConsumerCreditPurchaseResponse.js';
import type { ConsumerIdentityListResponse } from '../models/ConsumerIdentityListResponse.js';
import type { ConsumerKeyListResponse } from '../models/ConsumerKeyListResponse.js';
import type { ConsumerKeyResponse } from '../models/ConsumerKeyResponse.js';
import type { ConsumerSignupFormResponse } from '../models/ConsumerSignupFormResponse.js';
import type { ConsumerSignupListResponse } from '../models/ConsumerSignupListResponse.js';
import type { ConsumerSignupSettingsResponse } from '../models/ConsumerSignupSettingsResponse.js';
import type { ConsumerTeamMember } from '../models/ConsumerTeamMember.js';
import type { ConsumerTeamResponse } from '../models/ConsumerTeamResponse.js';
import type { ConsumerTeamUsageResponse } from '../models/ConsumerTeamUsageResponse.js';
import type { ConsumerUpgradeResponse } from '../models/ConsumerUpgradeResponse.js';
import type { ConsumerUpgradeResult } from '../models/ConsumerUpgradeResult.js';
import type { CreateAPIConsumerCreditRequest } from '../models/CreateAPIConsumerCreditRequest.js';
import type { CreateAPIConsumerPlanRequest } from '../models/CreateAPIConsumerPlanRequest.js';
import type { CreateAPIConsumerRateCardRequest } from '../models/CreateAPIConsumerRateCardRequest.js';
import type { CreateAPIConsumerRequest } from '../models/CreateAPIConsumerRequest.js';
import type { CreateAPIConsumerUsageStatementRequest } from '../models/CreateAPIConsumerUsageStatementRequest.js';
import type { CreateConsumerBillingPortalRequest } from '../models/CreateConsumerBillingPortalRequest.js';
import type { CreateConsumerCreditPurchaseRequest } from '../models/CreateConsumerCreditPurchaseRequest.js';
import type { CreateConsumerKeyRequest } from '../models/CreateConsumerKeyRequest.js';
import type { CreateConsumerSignupRequest } from '../models/CreateConsumerSignupRequest.js';
import type { CreateConsumerSignupResponse } from '../models/CreateConsumerSignupResponse.js';
import type { CreateMCPContractOverrideRequest } from '../models/CreateMCPContractOverrideRequest.js';
import type { CreateStatementInvoiceRequest } from '../models/CreateStatementInvoiceRequest.js';
import type { InviteConsumerTeamMemberRequest } from '../models/InviteConsumerTeamMemberRequest.js';
import type { InviteConsumerTeamMemberResponse } from '../models/InviteConsumerTeamMemberResponse.js';
import type { JoinConsumerTeamRequest } from '../models/JoinConsumerTeamRequest.js';
import type { JoinConsumerTeamResponse } from '../models/JoinConsumerTeamResponse.js';
import type { MCPConsumerEmailResponse } from '../models/MCPConsumerEmailResponse.js';
import type { MCPContractOverride } from '../models/MCPContractOverride.js';
import type { MCPContractResponse } from '../models/MCPContractResponse.js';
import type { MCPListingResponse } from '../models/MCPListingResponse.js';
import type { MCPSellerStatsResponse } from '../models/MCPSellerStatsResponse.js';
import type { MCPServerStatusResponse } from '../models/MCPServerStatusResponse.js';
import type { PublicMCPListingResponse } from '../models/PublicMCPListingResponse.js';
import type { PutAPIConsumerBillingPolicyRequest } from '../models/PutAPIConsumerBillingPolicyRequest.js';
import type { PutAPIConsumerSpendCapRequest } from '../models/PutAPIConsumerSpendCapRequest.js';
import type { PutAPIConsumerTrialRequest } from '../models/PutAPIConsumerTrialRequest.js';
import type { PutConsumerCredentialFieldRequest } from '../models/PutConsumerCredentialFieldRequest.js';
import type { PutConsumerCredentialRequest } from '../models/PutConsumerCredentialRequest.js';
import type { PutConsumerSignupRequest } from '../models/PutConsumerSignupRequest.js';
import type { PutMCPConsumerEmailRequest } from '../models/PutMCPConsumerEmailRequest.js';
import type { PutMCPListingRequest } from '../models/PutMCPListingRequest.js';
import type { RemoveConsumerTeamMemberResponse } from '../models/RemoveConsumerTeamMemberResponse.js';
import type { StartConsumerUpgradeRequest } from '../models/StartConsumerUpgradeRequest.js';
import type { StatementInvoiceExportResponse } from '../models/StatementInvoiceExportResponse.js';
import type { TransferConsumerTeamRequest } from '../models/TransferConsumerTeamRequest.js';
import type { UpdateAPIConsumerPlanLimitsRequest } from '../models/UpdateAPIConsumerPlanLimitsRequest.js';
import type { UpdateConsumerTeamMemberRequest } from '../models/UpdateConsumerTeamMemberRequest.js';
import type { CancelablePromise } from '../core/CancelablePromise.js';
import { OpenAPI } from '../core/OpenAPI.js';
import { request as __request } from '../core/request.js';
export class ConsumersService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * Read your own month-to-date usage and spend with your consumer key.
   * For an app's customers, not operators. Authenticate with a consumer
   * key that carries the billing scope. The amount is priced like the
   * next statement, but late usage can still change it.
   *
   * @returns ConsumerBillingSummaryResponse The consumer's month to date.
   * @throws ApiError
   */
  public static getConsumerBillingSummary({
    slug,
  }: {
    /**
     * The app whose consumer key authenticates the request.
     */
    slug: string,
  }): CancelablePromise<ConsumerBillingSummaryResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/consumer-billing/{slug}',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `The consumer key lacks the billing scope.`,
        429: `The key exceeded 60 billing requests per minute (\`consumer_billing_rate_limited\`).`,
      },
    });
  }
  /**
   * Read your own daily usage with your consumer key.
   * @returns ConsumerBillingUsageResponse Requests and billable units per UTC day.
   * @throws ApiError
   */
  public static getConsumerBillingUsage({
    slug,
    since,
    until,
    breakdown = false,
  }: {
    /**
     * The app whose usage is read.
     */
    slug: string,
    /**
     * RFC 3339 start (default the start of the current UTC month).
     */
    since?: string,
    /**
     * RFC 3339 end, at most 31 days after since (default now).
     */
    until?: string,
    /**
     * Include totals for your consumer, grouped by route and meter.
     */
    breakdown?: boolean,
  }): CancelablePromise<ConsumerBillingUsageResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/consumer-billing/{slug}/usage',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
        'until': until,
        'breakdown': breakdown,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `This consumer key has no billing scope.`,
        429: `Too many billing requests for this key.`,
      },
    });
  }
  /**
   * Read your own finalized statements and invoice status with your consumer key.
   * @returns ConsumerBillingStatementsResponse The latest 24 finalized statements, newest first, each with its invoice's payment status.
   * @throws ApiError
   */
  public static listConsumerBillingStatements({
    slug,
  }: {
    /**
     * The app whose statements are read.
     */
    slug: string,
  }): CancelablePromise<ConsumerBillingStatementsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/consumer-billing/{slug}/statements',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `A consumer key without the billing scope cannot list statements.`,
        429: `Statement reads for this key are rate limited.`,
      },
    });
  }
  /**
   * List the plans you can switch to with your consumer key.
   * @returns ConsumerBillingPlansResponse Your current plan, the offered plans and what you may do on your own.
   * @throws ApiError
   */
  public static listConsumerBillingPlans({
    slug,
  }: {
    /**
     * The app whose plans the consumer reads.
     */
    slug: string,
  }): CancelablePromise<ConsumerBillingPlansResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/consumer-billing/{slug}/plans',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `The consumer key lacks the billing scope to list plans.`,
        429: `Plan reads for this key are rate limited.`,
      },
    });
  }
  /**
   * Switch to another offered plan from the next minute with your consumer key.
   * Only when the app owner lets customers change plans. The app owner
   * gets a consumer.plan_changed webhook.
   *
   * @returns ConsumerBillingPlanChangeResponse The scheduled plan change.
   * @throws ApiError
   */
  public static changeConsumerBillingPlan({
    slug,
    requestBody,
  }: {
    /**
     * The app whose plan the consumer changes.
     */
    slug: string,
    requestBody: ChangeConsumerBillingPlanRequest,
  }): CancelablePromise<ConsumerBillingPlanChangeResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/consumer-billing/{slug}/plan',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `The consumer key lacks the billing scope to change plans.`,
        409: `Plan changes are not offered (\`consumer_self_service_unavailable\`), you are already on the plan, or a change is pending.`,
        422: `The plan is not one of the offered plans.`,
        429: `Plan changes for this key are rate limited.`,
      },
    });
  }
  /**
   * List the prepaid credit packs available to your consumer.
   * @returns ConsumerCreditPacksResponse The credit packs offered to this consumer, possibly empty.
   * @throws ApiError
   */
  public static listConsumerCreditPacks({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ConsumerCreditPacksResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/consumer-billing/{slug}/credit-packs',
      path: {
        'slug': slug,
      },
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
   * Start or resume a one-time Stripe Checkout for a credit pack.
   * Choose a unique purchase_id and reuse it when retrying the same pack.
   * A consumer can have one pending purchase at a time. Granting credit
   * requires Stripe to confirm the exact live payment amount and currency.
   *
   * @returns ConsumerCreditPurchaseResponse The purchase, with a checkout URL when the session is open.
   * @throws ApiError
   */
  public static createConsumerCreditPurchase({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateConsumerCreditPurchaseRequest,
  }): CancelablePromise<ConsumerCreditPurchaseResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/consumer-billing/{slug}/credit-purchases',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        409: `code: conflict`,
        422: `The purchase ID or pack ID is invalid, or Stripe rejected the new checkout.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        502: `Stripe Checkout could not be reached or opened.`,
      },
    });
  }
  /**
   * Read your purchase and its credit grant receipt.
   * @returns ConsumerCreditPurchaseResponse The latest state of the caller's purchase.
   * @throws ApiError
   */
  public static getConsumerCreditPurchase({
    slug,
    purchaseId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The UUID supplied when the purchase began.
     */
    purchaseId: string,
  }): CancelablePromise<ConsumerCreditPurchaseResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/consumer-billing/{slug}/credit-purchases/{purchase_id}',
      path: {
        'slug': slug,
        'purchase_id': purchaseId,
      },
      errors: {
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
   * Open Stripe's customer portal to update your card and see invoices.
   * For consumers billed through the app owner's Stripe (external_ref
   * cus_...). The URL is short-lived; return_url defaults to the app's
   * sign-up return URL.
   *
   * @returns ConsumerBillingPortalResponse The portal URL to send the customer to.
   * @throws ApiError
   */
  public static createConsumerBillingPortalSession({
    slug,
    requestBody,
  }: {
    /**
     * The app whose billing portal the consumer opens.
     */
    slug: string,
    requestBody?: CreateConsumerBillingPortalRequest,
  }): CancelablePromise<ConsumerBillingPortalResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/consumer-billing/{slug}/portal',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `The consumer key lacks the billing scope to open the portal.`,
        409: `The account is not billed through Stripe, or the owner's Stripe portal is not set up (\`consumer_self_service_unavailable\`).`,
        422: `return_url is not an https URL.`,
        429: `Portal sessions for this key are rate limited.`,
        502: `Stripe could not be reached for the portal (\`billing_provider_unavailable\`).`,
        503: `Stripe could not be reached for the portal (\`billing_provider_unavailable\`). Sent as 503 by the public edge.`,
      },
    });
  }
  /**
   * Close your account with your consumer key.
   * Only when the app owner lets customers close their account. Your
   * keys stop working at once; usage until then is still billed. The app
   * owner gets a consumer.closed webhook.
   *
   * @returns ConsumerBillingCloseResponse The closed account.
   * @throws ApiError
   */
  public static closeConsumerBillingAccount({
    slug,
  }: {
    /**
     * The app whose account the consumer closes.
     */
    slug: string,
  }): CancelablePromise<ConsumerBillingCloseResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/consumer-billing/{slug}/close',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `The consumer key lacks the billing scope to close the account.`,
        409: `Closing is not offered (\`consumer_self_service_unavailable\`).`,
        429: `Account closing for this key is rate limited.`,
      },
    });
  }
  /**
   * Read an app's public sign-up form.
   * For an app's prospective customers; needs no credential.
   * @returns ConsumerSignupFormResponse The app's display name, offered plans and their current prices.
   * @throws ApiError
   */
  public static getConsumerSignupForm({
    slug,
  }: {
    /**
     * The app customers sign up for.
     */
    slug: string,
  }): CancelablePromise<ConsumerSignupFormResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/consumer-signup/{slug}',
      path: {
        'slug': slug,
      },
      errors: {
        404: `code: not_found`,
        429: `Too many requests from this address (\`consumer_signup_rate_limited\`).`,
      },
    });
  }
  /**
   * Start a sign-up and get a Stripe Checkout URL to save a card.
   * Needs no credential. Creates a Stripe customer in the app owner's
   * Stripe account and a setup-mode Checkout Session; nothing is charged.
   * The claim token is returned only here and completes the sign-up
   * within 24 hours.
   *
   * @returns CreateConsumerSignupResponse The sign-up, its Checkout URL and claim token.
   * @throws ApiError
   */
  public static createConsumerSignup({
    slug,
    requestBody,
  }: {
    /**
     * The app customers sign up for.
     */
    slug: string,
    requestBody: CreateConsumerSignupRequest,
  }): CancelablePromise<CreateConsumerSignupResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/consumer-signup/{slug}',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        404: `code: not_found`,
        422: `An invalid email or name, or a plan that is not offered.`,
        429: `Too many sign-ups from this address (\`consumer_signup_rate_limited\`) or for the app today (\`consumer_signup_daily_limit\`).`,
        502: `Stripe could not be reached (\`billing_provider_unavailable\`).`,
        503: `The app's billing setup cannot take sign-ups (\`consumer_signup_unavailable\`).`,
      },
    });
  }
  /**
   * List which upstream credentials you have set, with your consumer key.
   * For an app's customers. Values are never returned. setup_url is a
   * short-lived signed link to the hosted page where the credentials can
   * be set in a browser.
   *
   * @returns ConsumerCredentialsResponse Your credential fields, whether each is set, and a hosted page link.
   * @throws ApiError
   */
  public static listConsumerCredentials({
    slug,
  }: {
    /**
     * The app whose credentials your consumer key reads.
     */
    slug: string,
  }): CancelablePromise<ConsumerCredentialsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/consumer-credentials/{slug}',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `Too many credential reads with this consumer key (\`consumer_credentials_rate_limited\`).`,
      },
    });
  }
  /**
   * Set one of your upstream credentials, with your consumer key.
   * The value is sealed at rest and sent to the app only on your own
   * requests. It applies to your next request.
   *
   * @returns void
   * @throws ApiError
   */
  public static putConsumerCredential({
    slug,
    name,
    requestBody,
  }: {
    /**
     * The app whose credential your consumer key changes.
     */
    slug: string,
    /**
     * The credential field to set or remove.
     */
    name: string,
    requestBody: PutConsumerCredentialRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/consumer-credentials/{slug}/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        422: `The value is empty, too long or fails the field's pattern, or the field is unknown (\`consumer_credential_invalid\`).`,
        429: `Too many credential writes with this consumer key (\`consumer_credentials_rate_limited\`).`,
        503: `Credential sealing is not configured on this platform (\`consumer_credentials_unavailable\`).`,
      },
    });
  }
  /**
   * Remove one of your upstream credentials, with your consumer key.
   * @returns void
   * @throws ApiError
   */
  public static deleteConsumerCredential({
    slug,
    name,
  }: {
    /**
     * The app whose credential your consumer key changes.
     */
    slug: string,
    /**
     * The credential field to set or remove.
     */
    name: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/consumer-credentials/{slug}/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `Too many credential removals with this consumer key (\`consumer_credentials_rate_limited\`).`,
      },
    });
  }
  /**
   * List your team's members and seats, with your consumer key.
   * For an app's customers (ADR-20261209184216). A key issued before
   * teams belongs to the owner. Owner and admins also get page_url, a
   * one-hour signed link to the hosted team page.
   *
   * @returns ConsumerTeamResponse The team.
   * @throws ApiError
   */
  public static listConsumerTeamMembers({
    slug,
    all,
  }: {
    /**
     * The app whose team members your consumer key lists or invites to.
     */
    slug: string,
    /**
     * true lists removed members too.
     */
    all?: boolean,
  }): CancelablePromise<ConsumerTeamResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/consumer-team/{slug}/members',
      path: {
        'slug': slug,
      },
      query: {
        'all': all,
      },
      errors: {
        401: `code: unauthorized`,
        429: `Too many team calls with this consumer key (\`consumer_team_rate_limited\`).`,
      },
    });
  }
  /**
   * Invite an address to your team, with your consumer key.
   * Owner and admins only. Active members and unexpired invites count
   * against the plan's seats. The join URL is returned only here; the
   * invite expires after 7 days.
   *
   * @returns InviteConsumerTeamMemberResponse The invite and its join URL.
   * @throws ApiError
   */
  public static inviteConsumerTeamMember({
    slug,
    requestBody,
  }: {
    /**
     * The app whose team members your consumer key lists or invites to.
     */
    slug: string,
    requestBody: InviteConsumerTeamMemberRequest,
  }): CancelablePromise<InviteConsumerTeamMemberResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/consumer-team/{slug}/members',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Your role cannot invite (\`consumer_team_forbidden\`), or the API takes no new members (\`consumer_teams_not_released\`).`,
        409: `Every seat is taken (\`consumer_team_member_cap\`, with limit and observed), or the address is already on the team.`,
        429: `More than 20 invites this hour (\`consumer_team_invite_rate_limited\`) or too many calls (\`consumer_team_rate_limited\`).`,
      },
    });
  }
  /**
   * Change a member's role or monthly unit cap, with your consumer key.
   * Owner and admins only. The owner changes only by transfer.
   * @returns ConsumerTeamMember The member.
   * @throws ApiError
   */
  public static updateConsumerTeamMember({
    slug,
    memberId,
    requestBody,
  }: {
    /**
     * The app whose team member your consumer key changes or removes.
     */
    slug: string,
    /**
     * The member to change or remove.
     */
    memberId: string,
    requestBody: UpdateConsumerTeamMemberRequest,
  }): CancelablePromise<ConsumerTeamMember> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/consumer-team/{slug}/members/{member_id}',
      path: {
        'slug': slug,
        'member_id': memberId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Your role cannot change members, or the target is the owner (\`consumer_team_forbidden\`).`,
        404: `code: not_found`,
        409: `The member was removed.`,
      },
    });
  }
  /**
   * Remove a member or cancel an invite, with your consumer key.
   * Owner and admins remove anyone but the owner; a member may remove
   * themselves. The member's keys are revoked in the same step.
   *
   * @returns RemoveConsumerTeamMemberResponse The removed member and how many keys were revoked.
   * @throws ApiError
   */
  public static removeConsumerTeamMember({
    slug,
    memberId,
  }: {
    /**
     * The app whose team member your consumer key changes or removes.
     */
    slug: string,
    /**
     * The member to change or remove.
     */
    memberId: string,
  }): CancelablePromise<RemoveConsumerTeamMemberResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/consumer-team/{slug}/members/{member_id}',
      path: {
        'slug': slug,
        'member_id': memberId,
      },
      errors: {
        401: `code: unauthorized`,
        403: `Your role cannot remove this member (\`consumer_team_forbidden\`).`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Make another active member the owner, with your consumer key.
   * Owner only. The old owner becomes an admin.
   * @returns void
   * @throws ApiError
   */
  public static transferConsumerTeam({
    slug,
    requestBody,
  }: {
    /**
     * The app whose team ownership your consumer key transfers.
     */
    slug: string,
    requestBody: TransferConsumerTeamRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/consumer-team/{slug}/transfer',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Only the owner transfers (\`consumer_team_forbidden\`).`,
        404: `code: not_found`,
        409: `The member is not active.`,
      },
    });
  }
  /**
   * Read each member's share of the team's usage, with your consumer key.
   * Sums whole UTC months, the current one included. Owner and admins
   * see every member; a member sees only their own row.
   *
   * @returns ConsumerTeamUsageResponse Per-member usage.
   * @throws ApiError
   */
  public static getConsumerTeamUsage({
    slug,
    months,
  }: {
    /**
     * The app whose team usage your consumer key reads.
     */
    slug: string,
    /**
     * Months to sum, 1 (default) to 12.
     */
    months?: number,
  }): CancelablePromise<ConsumerTeamUsageResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/consumer-team/{slug}/usage',
      path: {
        'slug': slug,
      },
      query: {
        'months': months,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
      },
    });
  }
  /**
   * Accept a team invite with its token.
   * No credential beyond the invite's token. On an API with consumer
   * keys the invite is accepted and the new member's first key is
   * returned once. On an API whose consumers sign in with OAuth, oauth
   * is true and nothing is accepted yet: the invitee connects the
   * server in their MCP client and joins on a sign-in whose verified
   * email is the invited address.
   *
   * @returns JoinConsumerTeamResponse The new member and, on key APIs, their key.
   * @throws ApiError
   */
  public static joinConsumerTeam({
    slug,
    requestBody,
  }: {
    /**
     * The app whose team the invite is for.
     */
    slug: string,
    requestBody: JoinConsumerTeamRequest,
  }): CancelablePromise<JoinConsumerTeamResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/consumer-signup/{slug}/join',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        404: `The invite is invalid, expired or used (\`consumer_team_invite_invalid\`).`,
        429: `Too many join attempts from this address (\`consumer_team_rate_limited\`).`,
      },
    });
  }
  /**
   * Read the hosted credentials page's state with its signed link token.
   * @returns ConsumerCredentialsResponse The fields the link's consumer can set and whether each is set.
   * @throws ApiError
   */
  public static getConsumerCredentialPageState({
    slug,
    token,
  }: {
    /**
     * The app the hosted credentials page belongs to.
     */
    slug: string,
    /**
     * The signed link token from the hosted page's URL.
     */
    token: string,
  }): CancelablePromise<ConsumerCredentialsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/consumer-signup/{slug}/credentials/state',
      path: {
        'slug': slug,
      },
      query: {
        'token': token,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `Too many page reads from this address (\`consumer_credentials_rate_limited\`).`,
      },
    });
  }
  /**
   * Set a credential from the hosted page with its signed link token.
   * @returns void
   * @throws ApiError
   */
  public static putConsumerCredentialFromPage({
    slug,
    name,
    requestBody,
  }: {
    /**
     * The app whose hosted page saves the credential.
     */
    slug: string,
    /**
     * The credential field the hosted page sets or removes.
     */
    name: string,
    requestBody: {
      /**
       * The signed link token that names the consumer.
       */
      token: string;
      /**
       * The credential value to seal.
       */
      value: string;
    },
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/consumer-signup/{slug}/credentials/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        422: `The page sent an empty or too long value, one that fails the field's pattern, or an unknown field (\`consumer_credential_invalid\`).`,
        429: `Too many page writes from this address (\`consumer_credentials_rate_limited\`).`,
        503: `The platform cannot seal credentials right now (\`consumer_credentials_unavailable\`).`,
      },
    });
  }
  /**
   * Remove a credential from the hosted page with its signed link token.
   * @returns void
   * @throws ApiError
   */
  public static deleteConsumerCredentialFromPage({
    slug,
    name,
    requestBody,
  }: {
    /**
     * The app whose hosted page saves the credential.
     */
    slug: string,
    /**
     * The credential field the hosted page sets or removes.
     */
    name: string,
    requestBody: {
      /**
       * The signed link token of the consumer whose credential to remove.
       */
      token: string;
    },
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/consumer-signup/{slug}/credentials/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `Too many page removals from this address (\`consumer_credentials_rate_limited\`).`,
      },
    });
  }
  /**
   * Read a sold MCP server's public listing.
   * Needs no credential. Serves while the seller has published a listing
   * and the app takes sign-ups: the tools as of the last publish, the
   * offered plans and their current prices, the sign-up link and install
   * links for MCP clients.
   *
   * @returns PublicMCPListingResponse The public listing with plans, sign-up and install links.
   * @throws ApiError
   */
  public static getPublicMcpListing({
    slug,
  }: {
    /**
     * The app whose public listing to read.
     */
    slug: string,
  }): CancelablePromise<PublicMCPListingResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/consumer-signup/{slug}/listing',
      path: {
        'slug': slug,
      },
      errors: {
        404: `code: not_found`,
        429: `Too many listing reads from this address (\`consumer_signup_rate_limited\`).`,
      },
    });
  }
  /**
   * Read a listed MCP server's registry server.json.
   * Needs no credential. The MCP registry server.json (schema
   * 2025-12-11) of a listing with a registry name, with one
   * streamable-http remote at the listed endpoint; submit it with
   * mcp-publisher.
   *
   * @returns any The server.json document.
   * @throws ApiError
   */
  public static getMcpListingServerJson({
    slug,
  }: {
    /**
     * The app whose registry server.json to read.
     */
    slug: string,
  }): CancelablePromise<Record<string, any>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/consumer-signup/{slug}/server.json',
      path: {
        'slug': slug,
      },
      errors: {
        404: `code: not_found`,
        429: `Too many server.json reads from this address (\`consumer_signup_rate_limited\`).`,
      },
    });
  }
  /**
   * Complete a sign-up once the card is saved and get a consumer key.
   * Needs no credential: the claim token proves the sign-up. Each call
   * returns a new key and revokes the one the sign-up issued before.
   *
   * @returns CompleteConsumerSignupResponse The customer's consumer and its new key, shown only here.
   * @throws ApiError
   */
  public static completeConsumerSignup({
    slug,
    signup,
    requestBody,
  }: {
    /**
     * The app the sign-up is for.
     */
    slug: string,
    /**
     * The sign-up to complete.
     */
    signup: string,
    requestBody: CompleteConsumerSignupRequest,
  }): CancelablePromise<CompleteConsumerSignupResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/consumer-signup/{slug}/signups/{signup}/complete',
      path: {
        'slug': slug,
        'signup': signup,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        403: `The app owner revoked this customer.`,
        404: `code: not_found`,
        409: `The card is not saved yet (\`consumer_signup_checkout_incomplete\`).`,
        410: `The sign-up is more than 24 hours old (\`consumer_signup_expired\`).`,
        429: `Too many completions from this address (\`consumer_signup_rate_limited\`).`,
        502: `Stripe could not be reached to confirm the card (\`billing_provider_unavailable\`).`,
        503: `The app's billing setup cannot complete sign-ups (\`consumer_signup_unavailable\`).`,
      },
    });
  }
  /**
   * Read the plans an upgrade link's customer can move to.
   * Needs no credential: the upgrade link's token
   * names the customer. A plan-limit `429` carries the link in
   * `upgrade_url`.
   *
   * @returns ConsumerUpgradeResponse The customer's plan, the offered plans and whether it has a saved card.
   * @throws ApiError
   */
  public static getConsumerUpgrade({
    slug,
    token,
  }: {
    /**
     * The app whose plan the customer changes.
     */
    slug: string,
    /**
     * The upgrade link's token.
     */
    token: string,
  }): CancelablePromise<ConsumerUpgradeResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/consumer-signup/{slug}/upgrade/plans',
      path: {
        'slug': slug,
      },
      query: {
        'token': token,
      },
      errors: {
        404: `The app takes no sign-ups, or the link is invalid or expired.`,
        409: `The app does not let customers change plans (\`consumer_self_service_unavailable\`).`,
        429: `Too many upgrade-page requests from this address (\`consumer_signup_rate_limited\`).`,
      },
    });
  }
  /**
   * Move an upgrade link's customer to another offered plan.
   * Needs no credential. A free plan, or any plan for a customer with a
   * saved card, changes from the next minute. A paid plan for a customer
   * without a card returns a Stripe Checkout URL to save one; Checkout
   * returns to the upgrade page, which completes the upgrade.
   *
   * @returns ConsumerUpgradeResult The changed plan, or the Checkout to save a card first.
   * @throws ApiError
   */
  public static startConsumerUpgrade({
    slug,
    requestBody,
  }: {
    /**
     * The app of the upgrade being started.
     */
    slug: string,
    requestBody: StartConsumerUpgradeRequest,
  }): CancelablePromise<ConsumerUpgradeResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/consumer-signup/{slug}/upgrade',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        404: `The app takes no sign-ups, or the upgrade link is invalid or expired.`,
        409: `Plan changes are off (\`consumer_self_service_unavailable\`) or one starts at the next minute already.`,
        422: `The plan is not offered.`,
        429: `Too many upgrade starts from this address (\`consumer_signup_rate_limited\`).`,
        502: `Stripe could not be reached to start Checkout (\`billing_provider_unavailable\`).`,
        503: `The app's billing setup cannot take cards (\`consumer_signup_unavailable\`).`,
      },
    });
  }
  /**
   * Finish an upgrade once Checkout saved the card.
   * Needs no credential: the upgrade link's token and the complete token
   * from the started upgrade prove it. Makes the new Stripe customer the
   * consumer's external_ref and changes the plan from the next minute.
   *
   * @returns ConsumerUpgradeResult The changed plan.
   * @throws ApiError
   */
  public static completeConsumerUpgrade({
    slug,
    requestBody,
  }: {
    /**
     * The app of the upgrade being completed.
     */
    slug: string,
    requestBody: CompleteConsumerUpgradeRequest,
  }): CancelablePromise<ConsumerUpgradeResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/consumer-signup/{slug}/upgrade/complete',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        404: `The app takes no sign-ups, or a token is invalid or expired.`,
        409: `The card is not saved yet (\`consumer_signup_checkout_incomplete\`), the consumer already has another payment account, or a plan change starts at the next minute already.`,
        429: `Too many upgrade completions from this address (\`consumer_signup_rate_limited\`).`,
        502: `Stripe could not be reached to finish the upgrade (\`billing_provider_unavailable\`).`,
        503: `The app's billing setup cannot save the card (\`consumer_signup_unavailable\`).`,
      },
    });
  }
  /**
   * List stable API consumer identities for an app.
   * @returns APIConsumerListResponse Consumer identities (never includes credentials).
   * @throws ApiError
   */
  public static listApiConsumers({
    slug,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Project environment slug. Omitted or production lists production's consumers; a stage's consumers are its own.
     */
    environment?: string,
  }): CancelablePromise<APIConsumerListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumers',
      path: {
        'slug': slug,
      },
      query: {
        'environment': environment,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Register a stable API consumer identity.
   * With `environment` set to a stage, the consumer and its keys belong
   * to that stage: the stage's hosts accept only its own consumers once it
   * has any, and production's until then. Plan assignments follow the
   * consumer; trials and billing apply to production consumers only. A
   * stage consumer may reuse a production `external_ref` and key names.
   * Creating a stage's consumer answers 501 `not_implemented` until the
   * platform enables it.
   *
   * @returns APIConsumerResponse The created consumer identity.
   * @throws ApiError
   */
  public static createApiConsumer({
    slug,
    requestBody,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateAPIConsumerRequest,
    /**
     * Project environment slug. Omitted or production creates a production consumer.
     */
    environment?: string,
  }): CancelablePromise<APIConsumerResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/consumers',
      path: {
        'slug': slug,
      },
      query: {
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Fetch one API consumer identity.
   * @returns APIConsumerResponse The consumer identity.
   * @throws ApiError
   */
  public static getApiConsumer({
    slug,
    consumerId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Target API consumer identity UUID.
     */
    consumerId: string,
  }): CancelablePromise<APIConsumerResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumers/{consumer_id}',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Revoke an API consumer identity.
   * @returns APIConsumerResponse The revoked consumer identity.
   * @throws ApiError
   */
  public static revokeApiConsumer({
    slug,
    consumerId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Target API consumer identity UUID.
     */
    consumerId: string,
  }): CancelablePromise<APIConsumerResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/consumers/{consumer_id}',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Read durable minute usage for one API consumer.
   * Returns idempotent request, error, and billable-unit counters for the
   * selected stable consumer. The ledger is independent from sampled
   * request telemetry. Anonymous traffic is retained separately and is
   * not charged to this consumer identity.
   *
   * @returns APIConsumerUsageResponse Durable API consumer usage over the requested window.
   * @throws ApiError
   */
  public static getApiConsumerUsage({
    slug,
    consumerId,
    since,
    until,
    breakdown = false,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer identity whose durable minute usage is returned.
     */
    consumerId: string,
    /**
     * RFC3339 lower bound. Defaults to the trailing 30 days.
     */
    since?: string,
    /**
     * RFC3339 exclusive upper bound, snapped to UTC midnight. Defaults to the next UTC midnight, so today is included.
     */
    until?: string,
    /**
     * Include separate usage totals by route and meter.
     */
    breakdown?: boolean,
  }): CancelablePromise<APIConsumerUsageResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/usage',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      query: {
        'since': since,
        'until': until,
        'breakdown': breakdown,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Read customer monetization milestones for one app.
   * Counts milestones independently for up to 50 recent app customer registrations in the last 120 days. Completed Stripe test signups and platform-managed customers are excluded.
   * @returns APIMonetizationFunnelResponse Registration cohort and observed pricing and live Stripe collection milestones.
   * @throws ApiError
   */
  public static getApiMonetizationFunnel({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<APIMonetizationFunnelResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/monetization-funnel',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Read first-invoice progress for one app customer.
   * Summarizes authoritative usage and pricing, the relevant statement and invoice, and any confirmed live payment.
   * @returns APIConsumerBillingProgressResponse Billing milestones with timestamps and a bounded recent usage check.
   * @throws ApiError
   */
  public static getApiConsumerBillingProgress({
    slug,
    consumerId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * App customer whose billing setup progress is being checked.
     */
    consumerId: string,
  }): CancelablePromise<APIConsumerBillingProgressResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/billing-progress',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Quote one API consumer's priced usage.
   * Applies the app's immutable, versioned request rate cards to durable
   * consumer usage. The result is a deterministic estimate, not an invoice
   * or a payment authorization. Usage before the first effective rate card
   * is returned as unpriced_units rather than silently treated as free.
   *
   * @returns APIConsumerUsageQuoteResponse Deterministic usage quote over the requested window.
   * @throws ApiError
   */
  public static getApiConsumerUsageQuote({
    slug,
    consumerId,
    since,
    until,
    breakdown = false,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer identity whose priced usage is returned.
     */
    consumerId: string,
    /**
     * Optional RFC3339 lower bound for the quote period; defaults to the trailing 30 days.
     */
    since?: string,
    /**
     * Optional RFC3339 exclusive upper bound for the quote period; defaults to the next UTC midnight, so today is included.
     */
    until?: string,
    /**
     * Include priced usage totals by route and meter.
     */
    breakdown?: boolean,
  }): CancelablePromise<APIConsumerUsageQuoteResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/usage/quote',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      query: {
        'since': since,
        'until': until,
        'breakdown': breakdown,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Check one API consumer's billed usage against request telemetry.
   * Compares successful requests in the billing ledger with successful
   * requests in request telemetry, hour by hour, so usage the ledger
   * never received is visible before a statement is invoiced. Only whole
   * UTC hours that have settled (10 minutes) and that telemetry still
   * retains (14 days) are checked. Telemetry is sampled, so it proves a
   * lower bound of missing usage but cannot prove completeness of every
   * request. Read-only; nothing is stored.
   *
   * @returns APIConsumerUsageCompletenessResponse Completeness of billed usage over the checked hours.
   * @throws ApiError
   */
  public static getApiConsumerUsageCompleteness({
    slug,
    consumerId,
    since,
    until,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer identity whose billed usage is checked.
     */
    consumerId: string,
    /**
     * RFC3339 start of the period to check, usually a statement's period_start.
     */
    since: string,
    /**
     * RFC3339 exclusive end of the period to check; at most 90 days after since.
     */
    until: string,
  }): CancelablePromise<APIConsumerUsageCompletenessResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/usage-completeness',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      query: {
        'since': since,
        'until': until,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * List durable API consumer usage statements.
   * Returns immutable quote snapshots newest period first.
   * @returns APIConsumerUsageStatementListResponse Durable usage statements for the consumer.
   * @throws ApiError
   */
  public static listApiConsumerUsageStatements({
    slug,
    consumerId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer identity whose durable usage statements are returned.
     */
    consumerId: string,
  }): CancelablePromise<APIConsumerUsageStatementListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/usage-statements',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Snapshot an API consumer usage quote or create a late-usage adjustment.
   * Creates an immutable statement revision for the explicit UTC-minute period. An unchanged draft replays. Changes supersede an open draft and late usage after finalization creates an adjustment. An administrator can submit a waiver for the exact unpriced model units on the latest held draft. The waiver records zero-charge coverage for those units in a new revision. Repeating the approval returns its revision. Additional unpriced units require a new approval.
   * @returns APIConsumerUsageStatementResponse An unchanged statement revision or a replay of the requested waiver approval.
   * @throws ApiError
   */
  public static createApiConsumerUsageStatement({
    slug,
    consumerId,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer identity whose durable usage statements are returned.
     */
    consumerId: string,
    requestBody: CreateAPIConsumerUsageStatementRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<APIConsumerUsageStatementResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/usage-statements',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_limit_apps | plan_limit_ram | plan_limit_concurrency | plan_min_instances_not_allowed | plan_limit_secrets | plan_cron_quota | app_layer_too_large | image_egress_denied`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `The statement period or waiver selection is invalid.`,
      },
    });
  }
  /**
   * Fetch one durable API consumer usage statement.
   * @returns APIConsumerUsageStatementResponse The immutable usage statement snapshot.
   * @throws ApiError
   */
  public static getApiConsumerUsageStatement({
    slug,
    consumerId,
    statementId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer identity whose statement is being read.
     */
    consumerId: string,
    /**
     * Durable usage statement UUID.
     */
    statementId: string,
  }): CancelablePromise<APIConsumerUsageStatementResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
        'statement_id': statementId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Finalize a fully priced API consumer usage statement.
   * Records the payable lifecycle transition; repeated calls are idempotent. A new transition emits a durable, signed usage_statement.finalized app webhook when a matching subscription exists.
   * @returns APIConsumerUsageStatementResponse The finalized usage statement.
   * @throws ApiError
   */
  public static finalizeApiConsumerUsageStatement({
    slug,
    consumerId,
    statementId,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer identity owning the statement.
     */
    consumerId: string,
    /**
     * Durable usage statement UUID to finalize.
     */
    statementId: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<APIConsumerUsageStatementResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}/finalize',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
        'statement_id': statementId,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Fetch a customer billing handoff receipt.
   * Returns the immutable external invoice reference recorded for a finalized usage statement.
   * @returns APIConsumerUsageStatementHandoffResponse The immutable billing handoff receipt.
   * @throws ApiError
   */
  public static getApiConsumerUsageStatementHandoff({
    slug,
    consumerId,
    statementId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer identity whose billing handoff is being recorded.
     */
    consumerId: string,
    /**
     * Durable usage statement UUID to hand off.
     */
    statementId: string,
  }): CancelablePromise<APIConsumerUsageStatementHandoffResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}/handoff',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
        'statement_id': statementId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Record a customer billing handoff for a finalized statement.
   * Claims a finalized usage statement for the customer's own billing system. Repeating the same claim returns the original receipt; a statement or external invoice ID cannot be claimed twice.
   * @returns APIConsumerUsageStatementHandoffResponse The existing billing handoff receipt.
   * @throws ApiError
   */
  public static claimApiConsumerUsageStatement({
    slug,
    consumerId,
    statementId,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer identity whose billing handoff is being recorded.
     */
    consumerId: string,
    /**
     * Durable usage statement UUID to hand off.
     */
    statementId: string,
    requestBody: ClaimAPIConsumerUsageStatementRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<APIConsumerUsageStatementHandoffResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}/handoff',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
        'statement_id': statementId,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Read the app consumer statement's invoice export.
   * @returns StatementInvoiceExportResponse The app consumer statement's export.
   * @throws ApiError
   */
  public static getApiConsumerUsageStatementInvoice({
    slug,
    consumerId,
    statementId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer whose statement is exported.
     */
    consumerId: string,
    /**
     * Finalized statement revision to export.
     */
    statementId: string,
  }): CancelablePromise<StatementInvoiceExportResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}/invoice',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
        'statement_id': statementId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Export a finalized app consumer statement as an invoice in Stripe, Paddle or Lago.
   * Exports one finalized app consumer statement revision to the
   * provider in the body (default stripe; connect it with
   * PUT /v1/account/billing-connections/{provider}).
   * The connection's collection mode decides whether the
   * provider keeps a draft, sends it or charges it. One item per rate card
   * and unit price, plus a rounding item, makes the invoice equal the
   * statement total rounded to the currency's minor unit; with a negative
   * line, Paddle and Lago get a single summary item instead. The
   * statement's handoff records the provider invoice ID on success. A retry
   * resumes the same invoice, a completed export is returned as is, and a
   * statement exports to one provider only. While another attempt is
   * exporting the statement the answer is 409
   * `statement_invoice_export_in_progress`; an export the provider refused
   * before creating an invoice can be retried with another customer or
   * provider. Currencies with up to three decimal
   * places; Paddle takes USD, EUR and GBP.
   *
   * @returns StatementInvoiceExportResponse The completed app consumer statement export.
   * @throws ApiError
   */
  public static exportApiConsumerUsageStatementInvoice({
    slug,
    consumerId,
    statementId,
    idempotencyKey,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer whose statement is exported.
     */
    consumerId: string,
    /**
     * Finalized statement revision to export.
     */
    statementId: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
    requestBody?: CreateStatementInvoiceRequest,
  }): CancelablePromise<StatementInvoiceExportResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}/invoice',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
        'statement_id': statementId,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `The app consumer statement or customer cannot be invoiced, or the provider rejected the request.`,
        502: `The provider could not be reached (\`billing_provider_unavailable\`); retry to resume the app consumer statement export.`,
        503: `The provider could not be reached (\`billing_provider_unavailable\`); retry to resume the app consumer statement export. Sent as 503 by the public edge.`,
      },
    });
  }
  /**
   * Export a finalized app consumer statement as a Stripe draft.
   * Requires a Stripe connection set to draft collection. Refuses an
   * unfinished export configured to send or charge, including when that
   * export started concurrently. Requires the same Stripe test or live
   * mode as the reviewed draft. Uses the verified customer link for that
   * Stripe account and mode, falling back to a Stripe customer ID in the
   * consumer's external reference. The export pins the customer for retries.
   * Repeating the request returns the same draft. Requires a verified
   * admin session with fresh MFA step-up.
   *
   * @returns StatementInvoiceExportResponse The completed Stripe draft export.
   * @throws ApiError
   */
  public static exportApiConsumerUsageStatementStripeDraft({
    slug,
    consumerId,
    statementId,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer whose finalized statement will be exported.
     */
    consumerId: string,
    /**
     * Finalized statement revision to turn into a Stripe draft.
     */
    statementId: string,
    requestBody: {
      /**
       * The Stripe mode reviewed before export.
       */
      livemode: boolean;
    },
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<StatementInvoiceExportResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}/invoice/draft',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
        'statement_id': statementId,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `The statement or Stripe customer cannot be invoiced.`,
        502: `Stripe could not be reached. Retry to resume the same export.`,
      },
    });
  }
  /**
   * List an app's immutable API consumer rate cards.
   * @returns APIConsumerRateCardListResponse Rate-card history in effective-time order.
   * @throws ApiError
   */
  public static listApiConsumerRateCards({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<APIConsumerRateCardListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/rate-cards',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Publish a new immutable API consumer rate card.
   * Publishes an app-level request price. Rate cards are append-only and
   * must use one currency per app. If effective_from is omitted, the card
   * starts at the next UTC minute.
   *
   * @returns APIConsumerRateCardResponse The newly published rate card.
   * @throws ApiError
   */
  public static createApiConsumerRateCard({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateAPIConsumerRateCardRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<APIConsumerRateCardResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/rate-cards',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_limit_apps | plan_limit_ram | plan_limit_concurrency | plan_min_instances_not_allowed | plan_limit_secrets | plan_cron_quota | app_layer_too_large | image_egress_denied`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * List an app's consumer plans.
   * @returns APIConsumerPlanListResponse Consumer plans by name.
   * @throws ApiError
   */
  public static listApiConsumerPlans({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<APIConsumerPlanListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumer-plans',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Create a named consumer plan.
   * A plan bundles enforcement limits with its own rate-card history
   * (rate cards created with plan_id). App-wide rate cards are the default
   * plan for consumers without an assignment. At most 20 plans per app.
   *
   * @returns APIConsumerPlanResponse The new plan.
   * @throws ApiError
   */
  public static createApiConsumerPlan({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateAPIConsumerPlanRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<APIConsumerPlanResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/consumer-plans',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_limit_apps | plan_limit_ram | plan_limit_concurrency | plan_min_instances_not_allowed | plan_limit_secrets | plan_cron_quota | app_layer_too_large | image_egress_denied`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Replace a consumer plan's limits.
   * Limits are enforcement, not prices, so they change in place; the gateway applies them within 15 seconds. Prices change through new rate-card versions.
   * @returns APIConsumerPlanResponse The updated plan.
   * @throws ApiError
   */
  public static updateApiConsumerPlanLimits({
    slug,
    planId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer plan UUID.
     */
    planId: string,
    requestBody: UpdateAPIConsumerPlanLimitsRequest,
  }): CancelablePromise<APIConsumerPlanResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/consumer-plans/{plan_id}',
      path: {
        'slug': slug,
        'plan_id': planId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * List a consumer's plan assignments, oldest first.
   * @returns APIConsumerPlanAssignmentListResponse Append-only plan history.
   * @throws ApiError
   */
  public static listApiConsumerPlanAssignments({
    slug,
    consumerId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer whose plan assignments are listed or appended.
     */
    consumerId: string,
  }): CancelablePromise<APIConsumerPlanAssignmentListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/plan-assignments',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Move a consumer onto a plan from a UTC minute.
   * The assignment takes effect from effective_from (default the next minute; never in the past) and requires the target plan to have a rate card in force then. Statements price each minute with the plan in force; monthly allowances and tiers keep counting across the change. An empty plan_id returns the consumer to the default plan.
   * @returns APIConsumerPlanAssignmentResponse The new assignment.
   * @throws ApiError
   */
  public static assignApiConsumerPlan({
    slug,
    consumerId,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer whose plan assignments are listed or appended.
     */
    consumerId: string,
    requestBody: AssignAPIConsumerPlanRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<APIConsumerPlanAssignmentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/plan-assignments',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * List a consumer's prepaid credit grants, newest first, with the usable balance per currency.
   * @returns APIConsumerCreditListResponse The consumer's grants and balances.
   * @throws ApiError
   */
  public static listApiConsumerCredits({
    slug,
    consumerId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer whose prepaid credit is listed or granted.
     */
    consumerId: string,
  }): CancelablePromise<APIConsumerCreditListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/credits',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Grant a consumer prepaid credit.
   * Finalized statements in the credit's currency draw it down, the grant
   * that expires first before grants that never expire, in the same
   * transaction that finalizes them. Credit never pays more
   * than a statement's amount. A consumer holds at most 100 grants with
   * credit left.
   *
   * @returns APIConsumerCreditResponse The new grant.
   * @throws ApiError
   */
  public static createApiConsumerCredit({
    slug,
    consumerId,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer whose prepaid credit is listed or granted.
     */
    consumerId: string,
    requestBody: CreateAPIConsumerCreditRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<APIConsumerCreditResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/credits',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `The consumer already holds 100 grants with credit left.`,
        422: `Invalid currency, amount, note or expiry.`,
      },
    });
  }
  /**
   * Void what is left of a prepaid credit grant; credit already applied stays applied.
   * @returns APIConsumerCreditResponse The voided grant.
   * @throws ApiError
   */
  public static voidApiConsumerCredit({
    slug,
    consumerId,
    creditId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer that holds the credit.
     */
    consumerId: string,
    /**
     * Credit grant to void.
     */
    creditId: string,
  }): CancelablePromise<APIConsumerCreditResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/credits/{credit_id}',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
        'credit_id': creditId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Read a consumer's monthly spend cap and its last check.
   * @returns APIConsumerSpendCapResponse The cap and whether it is reached this month.
   * @throws ApiError
   */
  public static getApiConsumerSpendCap({
    slug,
    consumerId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer whose monthly spend is capped.
     */
    consumerId: string,
  }): CancelablePromise<APIConsumerSpendCapResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/spend-cap',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Set a consumer's monthly spend cap.
   * Once the month's amount due passes the cap, the gateway answers the
   * consumer with 402 `consumer_spend_cap_reached` until the month ends,
   * the cap rises or credit is added. The amount due is the month to
   * date priced like a statement, minus usable prepaid credit. The API
   * checks it every minute and at once when the cap or credit changes,
   * so a consumer can overshoot by about two minutes of traffic. A zero
   * cap allows prepaid usage only.
   *
   * @returns APIConsumerSpendCapResponse The stored cap, checked at once.
   * @throws ApiError
   */
  public static putApiConsumerSpendCap({
    slug,
    consumerId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer whose monthly spend is capped.
     */
    consumerId: string,
    requestBody: PutAPIConsumerSpendCapRequest,
  }): CancelablePromise<APIConsumerSpendCapResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/spend-cap',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        422: `Invalid currency or cap.`,
      },
    });
  }
  /**
   * Remove a consumer's spend cap.
   * @returns void
   * @throws ApiError
   */
  public static deleteApiConsumerSpendCap({
    slug,
    consumerId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer whose monthly spend is capped.
     */
    consumerId: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/spend-cap',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Read a consumer's free trial.
   * @returns APIConsumerTrialResponse The consumer's trial.
   * @throws ApiError
   */
  public static getApiConsumerTrial({
    slug,
    consumerId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer whose free trial is read or changed.
     */
    consumerId: string,
  }): CancelablePromise<APIConsumerTrialResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/trial',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Start a consumer's one free trial, or move the end of a running one.
   * Usage in the trial is priced at zero and consumes no included units.
   * A new trial starts at the next UTC minute; a running trial's end can
   * move, never before the next minute. A consumer whose trial has ended
   * cannot get another (409).
   *
   * @returns APIConsumerTrialResponse The stored trial.
   * @throws ApiError
   */
  public static putApiConsumerTrial({
    slug,
    consumerId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer whose free trial is read or changed.
     */
    consumerId: string,
    requestBody: PutAPIConsumerTrialRequest,
  }): CancelablePromise<APIConsumerTrialResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/trial',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `Invalid trial length or end.`,
      },
    });
  }
  /**
   * End a consumer's running trial at the next minute.
   * @returns void
   * @throws ApiError
   */
  public static endApiConsumerTrial({
    slug,
    consumerId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer whose free trial is read or changed.
     */
    consumerId: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/trial',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Read the app's overdue-invoice rule.
   * @returns APIConsumerBillingPolicyResponse The app's overdue rule.
   * @throws ApiError
   */
  public static getApiConsumerBillingPolicy({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<APIConsumerBillingPolicyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumer-billing-policy',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Refuse consumers whose exported invoice is unpaid some days after its due date.
   * Every 5 minutes the API places a hold on each consumer whose exported
   * invoice is open or uncollectible with an amount left at least
   * block_overdue_after_days past its due date, and lifts holds that no
   * longer apply. The gateway answers a held consumer with 402
   * `consumer_invoice_overdue`.
   *
   * @returns APIConsumerBillingPolicyResponse The stored rule.
   * @throws ApiError
   */
  public static putApiConsumerBillingPolicy({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: PutAPIConsumerBillingPolicyRequest,
  }): CancelablePromise<APIConsumerBillingPolicyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/consumer-billing-policy',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        422: `Days outside 0 to 365.`,
      },
    });
  }
  /**
   * Remove the app's overdue rule; holds lift at the next check.
   * @returns void
   * @throws ApiError
   */
  public static deleteApiConsumerBillingPolicy({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/consumer-billing-policy',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Read the credit packs an app offers.
   * @returns ConsumerCreditPackSettings The configured purchases and the app's checkout return URL.
   * @throws ApiError
   */
  public static getConsumerCreditPackSettings({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ConsumerCreditPackSettings> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumer-credit-packs',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Set the fixed-value packs customers can buy through the app owner's Stripe.
   * An empty pack list disables new purchases. Existing checkout sessions
   * keep the terms saved when the purchase started.
   *
   * @returns ConsumerCreditPackSettings The saved settings.
   * @throws ApiError
   */
  public static putConsumerCreditPackSettings({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: ConsumerCreditPackSettings,
  }): CancelablePromise<ConsumerCreditPackSettings> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/consumer-credit-packs',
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
        422: `The pack ID, label, return URL, amount, or currency is invalid.`,
      },
    });
  }
  /**
   * Read the app's self-service sign-up settings.
   * @returns ConsumerSignupSettingsResponse The app's sign-up settings and hosted page URL.
   * @throws ApiError
   */
  public static getConsumerSignup({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ConsumerSignupSettingsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumer-signup',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Let the app's customers sign up themselves and save a card with Stripe Checkout.
   * Customers sign up on the hosted page (page_url) or through the public
   * sign-up API: they pick one of plan_ids (none offers the default
   * plan), save a card in the account's own Stripe account, and get a
   * consumer key with key_scopes. Needs the account's Stripe billing
   * connection. A restricted Stripe key needs write access to Customers
   * and Checkout Sessions and read access to SetupIntents.
   *
   * @returns ConsumerSignupSettingsResponse The stored settings.
   * @throws ApiError
   */
  public static putConsumerSignup({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: PutConsumerSignupRequest,
  }): CancelablePromise<ConsumerSignupSettingsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/consumer-signup',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `A paid plan is offered and Stripe is not connected, or oauth_consumers is on and the gateway does not check the MCP server's OAuth tokens (no MCP jwt edge rule).`,
        422: `A provider other than Stripe, an unknown plan, an invalid scope or URL, or a value out of range.`,
      },
    });
  }
  /**
   * Turn sign-up off; pending sign-ups can no longer complete.
   * @returns void
   * @throws ApiError
   */
  public static deleteConsumerSignup({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/consumer-signup',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * List the upstream credentials the app's consumers supply.
   * @returns ConsumerCredentialFieldsResponse The app's credential fields with how many consumers set each.
   * @throws ApiError
   */
  public static listConsumerCredentialFields({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ConsumerCredentialFieldsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumer-credential-fields',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Declare or change an upstream credential the app's consumers supply.
   * Each consumer sets their own value. The gateway sends it on that
   * consumer's requests only (header delivery) or the app reads it with
   * the request's ticket (fetch delivery). A required field the consumer
   * has not set is refused before the app wakes.
   *
   * @returns ConsumerCredentialField The stored credential field.
   * @throws ApiError
   */
  public static putConsumerCredentialField({
    slug,
    name,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The credential field to declare, change or remove.
     */
    name: string,
    requestBody: PutConsumerCredentialFieldRequest,
  }): CancelablePromise<ConsumerCredentialField> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/consumer-credential-fields/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Consumer credentials are not released to this account (\`capability_not_released\`).`,
        404: `code: not_found`,
        422: `An invalid name, label, URL or pattern, or the app already has the most fields (\`consumer_credential_field_limit_exceeded\`, limit 8).`,
      },
    });
  }
  /**
   * Remove a credential field and every consumer's value for it.
   * @returns void
   * @throws ApiError
   */
  public static deleteConsumerCredentialField({
    slug,
    name,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The credential field to declare, change or remove.
     */
    name: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/consumer-credential-fields/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * List the app's latest 100 sign-ups, newest first.
   * @returns ConsumerSignupListResponse The app's sign-ups.
   * @throws ApiError
   */
  public static listConsumerSignups({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ConsumerSignupListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumer-signups',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Customer funnel, revenue, tool usage and near-limit customers of a sold MCP server.
   * Reads the app's consumers over UTC calendar months, the current month
   * to date last. Per month: sign-ups by source (oauth, signup, owner),
   * customers with billable units, paying customers, closures, requests,
   * units and revenue per currency. Closed months report billed revenue
   * from finalized statements before credits; the current month reports
   * an estimate priced as statements are. Tools come from the
   * `MCP /tools/<name>` billing labels: units and distinct customers over
   * the window, and this month's estimated revenue. near_limit lists open
   * customers at 80% or more of their plan's monthly units.
   * estimate_complete is false when the estimate priced only the 500
   * customers with the most units this month, or a customer could not be
   * priced.
   *
   * @returns MCPSellerStatsResponse The app's seller stats.
   * @throws ApiError
   */
  public static getMcpSellerStats({
    slug,
    months = 1,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Calendar months to read, 1 (this month, the default) to 12.
     */
    months?: number,
  }): CancelablePromise<MCPSellerStatsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/mcp-stats',
      path: {
        'slug': slug,
      },
      query: {
        'months': months,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Availability, error rate and latency of a sold MCP server from its consumers' real calls.
   * Sums the app's consumer calls over the last `days` UTC days, today to
   * date included, and per day. Refusals the gateway authored (auth,
   * limits, spend caps) are left out of `counted`. Availability is
   * 100 × (1 − platform_errors / counted); error_percent also counts the
   * 5xx the server returned. Latency covers calls the server answered.
   * enough_calls is false below 20 counted calls per day. No synthetic
   * probes: an idle server reports no calls. Needs the MCP server status
   * release.
   *
   * @returns MCPServerStatusResponse The server's status.
   * @throws ApiError
   */
  public static getMcpServerStatus({
    slug,
    days = 7,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UTC days to read, 1 to 90 (default 7).
     */
    days?: number,
  }): CancelablePromise<MCPServerStatusResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/mcp-status',
      path: {
        'slug': slug,
      },
      query: {
        'days': days,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Whether Gregale emails the app's consumers about breaking tool changes.
   * Consumer email (ADR-20261209184217 §5) is off by default. When on,
   * Gregale mails consumers only at addresses their OAuth issuer marked
   * verified, at most one email a day each, with an unsubscribe link.
   * 404 when the app has no sign-up settings.
   *
   * @returns MCPConsumerEmailResponse The setting.
   * @throws ApiError
   */
  public static getMcpConsumerEmail({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<MCPConsumerEmailResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumer-email',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Turn consumer email on or off.
   * Turning it on needs the MCP server status release; turning it off
   * never does. 404 when the app has no sign-up settings.
   *
   * @returns MCPConsumerEmailResponse The server's consumer email setting after the change.
   * @throws ApiError
   */
  public static putMcpConsumerEmail({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: PutMCPConsumerEmailRequest,
  }): CancelablePromise<MCPConsumerEmailResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/consumer-email',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Read a sold MCP server's published listing.
   * @returns MCPListingResponse The app's published listing.
   * @throws ApiError
   */
  public static getMcpListing({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<MCPListingResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/mcp-listing',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Publish or refresh a sold MCP server's public listing.
   * Publishes the server's title, summary, endpoint and tools as they are
   * now; the page shows this snapshot until the next publish, which bumps
   * version. The endpoint must be https on the app's own host. The page
   * serves while the app takes sign-ups. With registry_name set, the
   * listing also serves an MCP registry server.json. The tools are
   * scanned for prompt injection; high-severity findings refuse the
   * publish (422 `mcp_tool_scan_blocked`, with `tool_scan_findings`)
   * unless scan_review_reason says why they are safe. behavior_checks
   * stores example calls every production deploy must pass.
   *
   * @returns MCPListingResponse The published listing.
   * @throws ApiError
   */
  public static putMcpListing({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: PutMCPListingRequest,
  }): CancelablePromise<MCPListingResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/mcp-listing',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        413: `The request body is above 1.5 MiB (\`request_too_large\`).`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * Take a sold MCP server's public listing down.
   * @returns void
   * @throws ApiError
   */
  public static deleteMcpListing({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/mcp-listing',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `The app does not exist or has no published listing.`,
      },
    });
  }
  /**
   * Read the tool contract a listed MCP server's production deploys are held to.
   * A listing published with a contract gates production deploys: a
   * candidate whose MCP tools break it is not promoted unless an override
   * admits it. The baseline is the listing's contract, or the newest
   * accepted candidate's since the listing was published. Lists the
   * newest checks and the open overrides.
   *
   * @returns MCPContractResponse The contract, its checks and open overrides.
   * @throws ApiError
   */
  public static getMcpContract({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<MCPContractResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/mcp-contract',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Let the next breaking production deploy of a listed MCP server ship.
   * Records why paying customers' tools may break. The override admits
   * one breaking or unverified candidate before it expires (one hour by
   * default, at most 24 hours); an app holds at most five open
   * overrides. The webhook event mcp.contract.changed and the listing's
   * changelog tell customers about the change once it is live.
   *
   * @returns MCPContractOverride The override.
   * @throws ApiError
   */
  public static createMcpContractOverride({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateMCPContractOverrideRequest,
  }): CancelablePromise<MCPContractOverride> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/mcp-contract/overrides',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `The app already holds five open overrides (\`conflict\`).`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * List the OAuth sign-ins of the app's MCP server and the consumers they bill to, newest first.
   * @returns ConsumerIdentityListResponse The app's consumer identities.
   * @throws ApiError
   */
  public static listConsumerIdentities({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ConsumerIdentityListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumer-identities',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Unlink an OAuth sign-in from its consumer; the next sign-in enrolls again or links by key.
   * @returns void
   * @throws ApiError
   */
  public static deleteConsumerIdentity({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The identity to unlink, as listed by the consumer identities endpoint.
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/consumer-identities/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * List the consumers the gateway refuses because of an overdue invoice.
   * @returns APIConsumerOverdueHoldListResponse The app's held consumers, oldest due date first.
   * @throws ApiError
   */
  public static listApiConsumerOverdueHolds({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<APIConsumerOverdueHoldListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumer-overdue-holds',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * List the plan usage alerts a consumer crossed.
   * Returns up to 100 recorded crossings of the consumer's plan alert
   * thresholds, newest first. Each crossing also emitted one
   * consumer.usage_threshold webhook; this list reconciles missed
   * deliveries.
   *
   * @returns APIConsumerUsageAlertListResponse The consumer's usage alerts.
   * @throws ApiError
   */
  public static listApiConsumerUsageAlerts({
    slug,
    consumerId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Consumer whose usage alerts are listed.
     */
    consumerId: string,
  }): CancelablePromise<APIConsumerUsageAlertListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/usage-alerts',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Fetch one API consumer rate card.
   * @returns APIConsumerRateCardResponse The requested immutable rate card.
   * @throws ApiError
   */
  public static getApiConsumerRateCard({
    slug,
    rateCardId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Immutable API consumer rate-card UUID.
     */
    rateCardId: string,
  }): CancelablePromise<APIConsumerRateCardResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/rate-cards/{rate_card_id}',
      path: {
        'slug': slug,
        'rate_card_id': rateCardId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * List credentials for an API consumer (secret omitted).
   * @returns ConsumerKeyListResponse Consumer keys without plaintext secrets.
   * @throws ApiError
   */
  public static listConsumerKeys({
    slug,
    consumerId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * API consumer identity UUID owning these credentials.
     */
    consumerId: string,
  }): CancelablePromise<ConsumerKeyListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/keys',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Issue a new consumer credential. Plaintext is returned once.
   * @returns ConsumerKeyResponse The created credential; key is returned exactly once.
   * @throws ApiError
   */
  public static createConsumerKey({
    slug,
    consumerId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * API consumer identity UUID owning these credentials.
     */
    consumerId: string,
    requestBody: CreateConsumerKeyRequest,
  }): CancelablePromise<ConsumerKeyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/keys',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        402: `code: plan_limit_apps | plan_limit_ram | plan_limit_concurrency | plan_min_instances_not_allowed | plan_limit_secrets | plan_cron_quota | app_layer_too_large | image_egress_denied`,
        403: `code: plan_limit_apps | plan_limit_ram | plan_limit_concurrency | plan_min_instances_not_allowed | plan_limit_secrets | plan_cron_quota | app_layer_too_large | image_egress_denied`,
      },
    });
  }
  /**
   * Revoke a consumer credential.
   * @returns ConsumerKeyResponse The revoked credential (secret omitted).
   * @throws ApiError
   */
  public static revokeConsumerKey({
    slug,
    consumerId,
    keyId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * API consumer identity UUID for the key being revoked.
     */
    consumerId: string,
    /**
     * Consumer credential UUID.
     */
    keyId: string,
  }): CancelablePromise<ConsumerKeyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/keys/{key_id}',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
        'key_id': keyId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
}
