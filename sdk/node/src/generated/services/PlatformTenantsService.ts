/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { APIConsumerResponse } from '../models/APIConsumerResponse.js';
import type { ApplyPlatformTenantCredentialsRequest } from '../models/ApplyPlatformTenantCredentialsRequest.js';
import type { ApplyPlatformTenantCredentialsResponse } from '../models/ApplyPlatformTenantCredentialsResponse.js';
import type { ApplyPlatformTenantOffboardingRequest } from '../models/ApplyPlatformTenantOffboardingRequest.js';
import type { ApplyPlatformTenantReconciliationRequest } from '../models/ApplyPlatformTenantReconciliationRequest.js';
import type { ApplyPlatformTenantRequest } from '../models/ApplyPlatformTenantRequest.js';
import type { ApplyPlatformTenantResponse } from '../models/ApplyPlatformTenantResponse.js';
import type { ApplyPlatformTenantSelfConsumersRequest } from '../models/ApplyPlatformTenantSelfConsumersRequest.js';
import type { ApplyPlatformTenantSelfConsumersResponse } from '../models/ApplyPlatformTenantSelfConsumersResponse.js';
import type { AppWebhookDeliveryAttemptListResponse } from '../models/AppWebhookDeliveryAttemptListResponse.js';
import type { AppWebhookDeliveryHealthResponse } from '../models/AppWebhookDeliveryHealthResponse.js';
import type { AppWebhookDeliveryListResponse } from '../models/AppWebhookDeliveryListResponse.js';
import type { AppWebhookRetryDeliveryResponse } from '../models/AppWebhookRetryDeliveryResponse.js';
import type { AssignPlatformTenantPlanRequest } from '../models/AssignPlatformTenantPlanRequest.js';
import type { AsyncInvokeResponse } from '../models/AsyncInvokeResponse.js';
import type { ClaimAPIConsumerUsageStatementRequest } from '../models/ClaimAPIConsumerUsageStatementRequest.js';
import type { CreateAPIConsumerCreditRequest } from '../models/CreateAPIConsumerCreditRequest.js';
import type { CreateAPIConsumerUsageStatementRequest } from '../models/CreateAPIConsumerUsageStatementRequest.js';
import type { CreatePlatformTenantAccessTokenRequest } from '../models/CreatePlatformTenantAccessTokenRequest.js';
import type { CreatePlatformTenantAccessTokenResponse } from '../models/CreatePlatformTenantAccessTokenResponse.js';
import type { CreatePlatformTenantFeatureRequest } from '../models/CreatePlatformTenantFeatureRequest.js';
import type { CreatePlatformTenantFeatureRouteRequest } from '../models/CreatePlatformTenantFeatureRouteRequest.js';
import type { CreatePlatformTenantFeatureRouteResponse } from '../models/CreatePlatformTenantFeatureRouteResponse.js';
import type { CreatePlatformTenantRateCardRequest } from '../models/CreatePlatformTenantRateCardRequest.js';
import type { CreatePlatformTenantRequest } from '../models/CreatePlatformTenantRequest.js';
import type { CreatePlatformTenantSelfConsumerRequest } from '../models/CreatePlatformTenantSelfConsumerRequest.js';
import type { CreatePlatformTenantSelfHostnameRequest } from '../models/CreatePlatformTenantSelfHostnameRequest.js';
import type { CreatePlatformTenantWebhookRequest } from '../models/CreatePlatformTenantWebhookRequest.js';
import type { CreateStatementInvoiceRequest } from '../models/CreateStatementInvoiceRequest.js';
import type { GrantPlatformTenantFeatureRequest } from '../models/GrantPlatformTenantFeatureRequest.js';
import type { LinkPlatformTenantConsumerRequest } from '../models/LinkPlatformTenantConsumerRequest.js';
import type { LinkPlatformTenantSurfaceRequest } from '../models/LinkPlatformTenantSurfaceRequest.js';
import type { PlanPlatformTenantReconciliationRequest } from '../models/PlanPlatformTenantReconciliationRequest.js';
import type { PlatformTenantAccessTokenListResponse } from '../models/PlatformTenantAccessTokenListResponse.js';
import type { PlatformTenantAccessTokenResponse } from '../models/PlatformTenantAccessTokenResponse.js';
import type { PlatformTenantActivationResponse } from '../models/PlatformTenantActivationResponse.js';
import type { PlatformTenantActivityResponse } from '../models/PlatformTenantActivityResponse.js';
import type { PlatformTenantBillingPolicyResponse } from '../models/PlatformTenantBillingPolicyResponse.js';
import type { PlatformTenantConsumerProvisioningPolicyResponse } from '../models/PlatformTenantConsumerProvisioningPolicyResponse.js';
import type { PlatformTenantCredentialPolicyResponse } from '../models/PlatformTenantCredentialPolicyResponse.js';
import type { PlatformTenantCredentialsResponse } from '../models/PlatformTenantCredentialsResponse.js';
import type { PlatformTenantCreditListResponse } from '../models/PlatformTenantCreditListResponse.js';
import type { PlatformTenantCreditResponse } from '../models/PlatformTenantCreditResponse.js';
import type { PlatformTenantDetailResponse } from '../models/PlatformTenantDetailResponse.js';
import type { PlatformTenantFeatureGrantResponse } from '../models/PlatformTenantFeatureGrantResponse.js';
import type { PlatformTenantFeatureListResponse } from '../models/PlatformTenantFeatureListResponse.js';
import type { PlatformTenantFeatureResponse } from '../models/PlatformTenantFeatureResponse.js';
import type { PlatformTenantFeatureRouteListResponse } from '../models/PlatformTenantFeatureRouteListResponse.js';
import type { PlatformTenantFeaturesResponse } from '../models/PlatformTenantFeaturesResponse.js';
import type { PlatformTenantHostnamePolicyResponse } from '../models/PlatformTenantHostnamePolicyResponse.js';
import type { PlatformTenantInvocationResponse } from '../models/PlatformTenantInvocationResponse.js';
import type { PlatformTenantListResponse } from '../models/PlatformTenantListResponse.js';
import type { PlatformTenantOffboardingApplyResponse } from '../models/PlatformTenantOffboardingApplyResponse.js';
import type { PlatformTenantOffboardingPlanResponse } from '../models/PlatformTenantOffboardingPlanResponse.js';
import type { PlatformTenantOffboardingReceiptListResponse } from '../models/PlatformTenantOffboardingReceiptListResponse.js';
import type { PlatformTenantOffboardingReceiptResponse } from '../models/PlatformTenantOffboardingReceiptResponse.js';
import type { PlatformTenantOverdueHoldListResponse } from '../models/PlatformTenantOverdueHoldListResponse.js';
import type { PlatformTenantPlanAssignmentListResponse } from '../models/PlatformTenantPlanAssignmentListResponse.js';
import type { PlatformTenantPlanAssignmentResponse } from '../models/PlatformTenantPlanAssignmentResponse.js';
import type { PlatformTenantPlanListResponse } from '../models/PlatformTenantPlanListResponse.js';
import type { PlatformTenantPlanRequest } from '../models/PlatformTenantPlanRequest.js';
import type { PlatformTenantPlanResponse } from '../models/PlatformTenantPlanResponse.js';
import type { PlatformTenantRateCardListResponse } from '../models/PlatformTenantRateCardListResponse.js';
import type { PlatformTenantRateCardResponse } from '../models/PlatformTenantRateCardResponse.js';
import type { PlatformTenantReconciliationApplyResponse } from '../models/PlatformTenantReconciliationApplyResponse.js';
import type { PlatformTenantReconciliationPlanResponse } from '../models/PlatformTenantReconciliationPlanResponse.js';
import type { PlatformTenantReconciliationReceiptListResponse } from '../models/PlatformTenantReconciliationReceiptListResponse.js';
import type { PlatformTenantReconciliationReceiptResponse } from '../models/PlatformTenantReconciliationReceiptResponse.js';
import type { PlatformTenantRequestBudgetResponse } from '../models/PlatformTenantRequestBudgetResponse.js';
import type { PlatformTenantResponse } from '../models/PlatformTenantResponse.js';
import type { PlatformTenantSelfActivationResponse } from '../models/PlatformTenantSelfActivationResponse.js';
import type { PlatformTenantSelfConsumerResponse } from '../models/PlatformTenantSelfConsumerResponse.js';
import type { PlatformTenantSelfConsumerRevocationResponse } from '../models/PlatformTenantSelfConsumerRevocationResponse.js';
import type { PlatformTenantSelfConsumersResponse } from '../models/PlatformTenantSelfConsumersResponse.js';
import type { PlatformTenantSelfFeaturesResponse } from '../models/PlatformTenantSelfFeaturesResponse.js';
import type { PlatformTenantSelfHealthResponse } from '../models/PlatformTenantSelfHealthResponse.js';
import type { PlatformTenantSelfHostnameResponse } from '../models/PlatformTenantSelfHostnameResponse.js';
import type { PlatformTenantSelfPlanChange } from '../models/PlatformTenantSelfPlanChange.js';
import type { PlatformTenantSelfPlanChangeRequest } from '../models/PlatformTenantSelfPlanChangeRequest.js';
import type { PlatformTenantSelfPlanResponse } from '../models/PlatformTenantSelfPlanResponse.js';
import type { PlatformTenantSelfStatementListResponse } from '../models/PlatformTenantSelfStatementListResponse.js';
import type { PlatformTenantSpendCapResponse } from '../models/PlatformTenantSpendCapResponse.js';
import type { PlatformTenantStatementHandoffResponse } from '../models/PlatformTenantStatementHandoffResponse.js';
import type { PlatformTenantStatementListResponse } from '../models/PlatformTenantStatementListResponse.js';
import type { PlatformTenantStatementResponse } from '../models/PlatformTenantStatementResponse.js';
import type { PlatformTenantSurfaceResponse } from '../models/PlatformTenantSurfaceResponse.js';
import type { PlatformTenantTrialResponse } from '../models/PlatformTenantTrialResponse.js';
import type { PlatformTenantUpgradeLinkResponse } from '../models/PlatformTenantUpgradeLinkResponse.js';
import type { PlatformTenantUpgradePageChangeRequest } from '../models/PlatformTenantUpgradePageChangeRequest.js';
import type { PlatformTenantUsageResponse } from '../models/PlatformTenantUsageResponse.js';
import type { PlatformTenantWebhookListResponse } from '../models/PlatformTenantWebhookListResponse.js';
import type { PlatformTenantWebhookResponse } from '../models/PlatformTenantWebhookResponse.js';
import type { PutAPIConsumerBillingPolicyRequest } from '../models/PutAPIConsumerBillingPolicyRequest.js';
import type { PutAPIConsumerSpendCapRequest } from '../models/PutAPIConsumerSpendCapRequest.js';
import type { PutAPIConsumerTrialRequest } from '../models/PutAPIConsumerTrialRequest.js';
import type { RenamePlatformTenantFeatureRequest } from '../models/RenamePlatformTenantFeatureRequest.js';
import type { RevokePlatformTenantSelfConsumersRequest } from '../models/RevokePlatformTenantSelfConsumersRequest.js';
import type { RotateAppWebhookSecretRequest } from '../models/RotateAppWebhookSecretRequest.js';
import type { RotateAppWebhookSecretResponse } from '../models/RotateAppWebhookSecretResponse.js';
import type { SetPlatformTenantConsumerProvisioningPolicyRequest } from '../models/SetPlatformTenantConsumerProvisioningPolicyRequest.js';
import type { SetPlatformTenantCredentialPolicyRequest } from '../models/SetPlatformTenantCredentialPolicyRequest.js';
import type { SetPlatformTenantHostnamePolicyRequest } from '../models/SetPlatformTenantHostnamePolicyRequest.js';
import type { SetPlatformTenantRequestBudgetRequest } from '../models/SetPlatformTenantRequestBudgetRequest.js';
import type { SetPlatformTenantStatusRequest } from '../models/SetPlatformTenantStatusRequest.js';
import type { StatementInvoiceExportResponse } from '../models/StatementInvoiceExportResponse.js';
import type { UpdatePlatformTenantWebhookRequest } from '../models/UpdatePlatformTenantWebhookRequest.js';
import type { CancelablePromise } from '../core/CancelablePromise.js';
import { OpenAPI } from '../core/OpenAPI.js';
import { request as __request } from '../core/request.js';
export class PlatformTenantsService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * List account-level platform customers.
   * @returns PlatformTenantListResponse One page of platform customers.
   * @throws ApiError
   */
  public static listPlatformTenants({
    limit = 100,
    offset,
    pageToken,
  }: {
    /**
     * Maximum number of platform tenants in this page.
     */
    limit?: number,
    /**
     * Zero-based offset for the account's tenant list.
     */
    offset?: number,
    /**
     * Opaque cursor returned as next_page_token. Cannot be combined with offset; use it for stable traversal while tenants are being created.
     */
    pageToken?: string,
  }): CancelablePromise<PlatformTenantListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants',
      query: {
        'limit': limit,
        'offset': offset,
        'page_token': pageToken,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
      },
    });
  }
  /**
   * Register an account-level end customer idempotently by external_ref.
   * @returns PlatformTenantResponse Existing customer with the same external_ref and name.
   * @throws ApiError
   */
  public static createPlatformTenant({
    requestBody,
  }: {
    requestBody: CreatePlatformTenantRequest,
  }): CancelablePromise<PlatformTenantResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        409: `code: conflict`,
      },
    });
  }
  /**
   * Atomically reconcile an additive customer onboarding bundle.
   * Atomically creates or reuses a platform tenant, app consumers, tenant surfaces, and hostname intent, or previews the same checks with dry_run. Existing surface IDs may also be linked. Omitted resources are not detached; keys are separate and DNS verification and certificate issuance remain asynchronous.
   * @returns ApplyPlatformTenantResponse Applied or previewed onboarding plan and current surface states.
   * @throws ApiError
   */
  public static applyPlatformTenant({
    requestBody,
  }: {
    requestBody: ApplyPlatformTenantRequest,
  }): CancelablePromise<ApplyPlatformTenantResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/apply',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Preview desired platform-tenant resource changes without applying them.
   * Validates a desired bundle and returns deterministic create, link, keep, removal-candidate, and unmanaged-retention entries. This endpoint is read-only; omitted managed resources are only candidates and are never detached, revoked, or deleted.
   * @returns PlatformTenantReconciliationPlanResponse Stable, read-only reconciliation plan for this tenant's desired consumer and surface bundle.
   * @throws ApiError
   */
  public static planPlatformTenantReconciliation({
    id,
    requestBody,
  }: {
    /**
     * Existing tenant UUID whose desired resource bundle is being previewed.
     */
    id: string,
    requestBody: PlanPlatformTenantReconciliationRequest,
  }): CancelablePromise<PlatformTenantReconciliationPlanResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/{id}/reconciliation-plan',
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
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * Preview a safe platform-tenant offboarding operation.
   * Returns the tenant status, a stable plan hash, and counts of the
   * proposed access and ownership changes. The plan describes suspending
   * the tenant, revoking linked consumer keys and tenant-bound access
   * tokens, disabling delegated provisioning policies, detaching only
   * platform-managed consumers and surfaces, and removing only
   * platform-managed hostnames. Unmanaged resources are retained. Usage,
   * billing statements, reconciliation receipts, and webhook subscriptions
   * are preserved. This endpoint is read-only; it does not reserve or
   * apply the plan.
   *
   * @returns PlatformTenantOffboardingPlanResponse Read-only summary of proposed offboarding actions and stable plan hash.
   * @throws ApiError
   */
  public static planPlatformTenantOffboarding({
    id,
  }: {
    /**
     * Existing platform tenant UUID to preview for offboarding.
     */
    id: string,
  }): CancelablePromise<PlatformTenantOffboardingPlanResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/{id}/offboarding-plan',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * Apply a current, explicitly confirmed platform-tenant offboarding plan.
   * Recomputes the read-only plan while locking the tenant and affected
   * resources, then applies all actions and persists a secret-free receipt
   * in one transaction only when `expected_plan_hash` matches. The request
   * requires an `Idempotency-Key`. Unmanaged resources and usage, billing,
   * reconciliation history, and webhook subscriptions are preserved. A
   * stale plan returns 409 and makes no changes.
   *
   * @returns PlatformTenantOffboardingApplyResponse Applied actions and durable receipt identifier.
   * @throws ApiError
   */
  public static applyPlatformTenantOffboarding({
    id,
    idempotencyKey,
    requestBody,
  }: {
    /**
     * Existing tenant UUID whose confirmed offboarding is being applied.
     */
    id: string,
    /**
     * Stable retry key for this offboarding operation.
     */
    idempotencyKey: string,
    requestBody: ApplyPlatformTenantOffboardingRequest,
  }): CancelablePromise<PlatformTenantOffboardingApplyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/{id}/offboarding-plan/apply',
      path: {
        'id': id,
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
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * List durable platform-tenant offboarding receipts.
   * @returns PlatformTenantOffboardingReceiptListResponse One page of immutable offboarding receipts.
   * @throws ApiError
   */
  public static listPlatformTenantOffboardingReceipts({
    id,
    pageSize = 50,
    pageToken,
  }: {
    /**
     * Platform tenant UUID whose durable offboarding history is being listed.
     */
    id: string,
    /**
     * Maximum number of durable offboarding receipts in this page, from 1 to 100.
     */
    pageSize?: number,
    /**
     * Opaque cursor returned by the preceding page.
     */
    pageToken?: string,
  }): CancelablePromise<PlatformTenantOffboardingReceiptListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/offboardings',
      path: {
        'id': id,
      },
      query: {
        'page_size': pageSize,
        'page_token': pageToken,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * Read one durable platform-tenant offboarding receipt.
   * @returns PlatformTenantOffboardingReceiptResponse Exact secret-free offboarding outcome.
   * @throws ApiError
   */
  public static getPlatformTenantOffboardingReceipt({
    id,
    receiptId,
  }: {
    /**
     * Platform tenant UUID that owns the requested receipt.
     */
    id: string,
    /**
     * Offboarding receipt UUID returned by the apply operation.
     */
    receiptId: string,
  }): CancelablePromise<PlatformTenantOffboardingReceiptResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/offboardings/{receipt_id}',
      path: {
        'id': id,
        'receipt_id': receiptId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Apply a current, explicitly confirmed tenant reconciliation plan.
   * Recomputes the ownership-aware plan inside the write transaction and
   * applies it only when `expected_plan_hash` matches the current preview.
   * The request requires an `Idempotency-Key`. Managed consumers and
   * surfaces are detached rather than deleted; omitted managed hostnames
   * declared through `surfaces` are removed. Unmanaged resources are never
   * changed. A stale plan returns 409 and makes no changes.
   *
   * @returns PlatformTenantReconciliationApplyResponse The confirmed reconciliation changes, applied atomically.
   * @throws ApiError
   */
  public static applyPlatformTenantReconciliation({
    id,
    idempotencyKey,
    requestBody,
  }: {
    /**
     * Existing tenant UUID whose confirmed plan is being applied.
     */
    id: string,
    /**
     * Stable retry key for this apply operation.
     */
    idempotencyKey: string,
    requestBody: ApplyPlatformTenantReconciliationRequest,
  }): CancelablePromise<PlatformTenantReconciliationApplyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/{id}/reconciliation-plan/apply',
      path: {
        'id': id,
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
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * List durable receipts for successful reconciliation applies.
   * Returns compact summaries newest first. Use a receipt_id to fetch the complete secret-free applied change list.
   * @returns PlatformTenantReconciliationReceiptListResponse Reconciliation receipt summaries.
   * @throws ApiError
   */
  public static listPlatformTenantReconciliationReceipts({
    id,
    pageSize = 50,
    pageToken,
  }: {
    /**
     * Existing tenant UUID whose reconciliation history is being read.
     */
    id: string,
    /**
     * Maximum number of receipt summaries to return, from 1 to 100.
     */
    pageSize?: number,
    /**
     * Opaque cursor returned by the preceding page; omit it for the newest receipts.
     */
    pageToken?: string,
  }): CancelablePromise<PlatformTenantReconciliationReceiptListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/reconciliations',
      path: {
        'id': id,
      },
      query: {
        'page_size': pageSize,
        'page_token': pageToken,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Read one immutable reconciliation receipt.
   * Returns the exact applied plan hash, timestamp, and change list. Desired request bodies and hostname challenge tokens are never persisted in receipts.
   * @returns PlatformTenantReconciliationReceiptResponse Immutable successful apply result.
   * @throws ApiError
   */
  public static getPlatformTenantReconciliationReceipt({
    id,
    receiptId,
  }: {
    /**
     * Existing tenant UUID that owns the receipt.
     */
    id: string,
    /**
     * Receipt UUID returned by the apply response or history listing.
     */
    receiptId: string,
  }): CancelablePromise<PlatformTenantReconciliationReceiptResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/reconciliations/{receipt_id}',
      path: {
        'id': id,
        'receipt_id': receiptId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Read one customer and its linked app consumers and tenant surfaces.
   * @returns PlatformTenantDetailResponse Customer with current resource links.
   * @throws ApiError
   */
  public static getPlatformTenant({
    id,
  }: {
    /**
     * Platform tenant UUID in the authenticated account.
     */
    id: string,
  }): CancelablePromise<PlatformTenantDetailResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}',
      path: {
        'id': id,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Suspend or resume linked consumer credentials and hostnames.
   * Anonymous traffic, independent JWT auth, and unrelated app domains keep their own access policy.
   * @returns PlatformTenantResponse Updated platform customer.
   * @throws ApiError
   */
  public static setPlatformTenantStatus({
    id,
    requestBody,
  }: {
    /**
     * Platform tenant UUID in the authenticated account.
     */
    id: string,
    requestBody: SetPlatformTenantStatusRequest,
  }): CancelablePromise<PlatformTenantResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/account/platform-tenants/{id}',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Link an existing same-account app consumer to this customer.
   * @returns APIConsumerResponse Linked consumer.
   * @throws ApiError
   */
  public static linkPlatformTenantConsumer({
    id,
    requestBody,
  }: {
    /**
     * Customer receiving the app-consumer link.
     */
    id: string,
    requestBody: LinkPlatformTenantConsumerRequest,
  }): CancelablePromise<APIConsumerResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/{id}/consumers',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Link an existing same-account tenant surface to this customer.
   * @returns PlatformTenantSurfaceResponse Linked surface.
   * @throws ApiError
   */
  public static linkPlatformTenantSurface({
    id,
    requestBody,
  }: {
    /**
     * Customer receiving the hostname-surface link.
     */
    id: string,
    requestBody: LinkPlatformTenantSurfaceRequest,
  }): CancelablePromise<PlatformTenantSurfaceResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/{id}/surfaces',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Read customer DNS, certificate, and routing readiness.
   * A read-only snapshot. Ready requires the tenant and every linked surface to be active, every hostname verified, a valid issued certificate, and tenant-surface routing enabled.
   * @returns PlatformTenantActivationResponse Observed activation state and DNS TXT challenges.
   * @throws ApiError
   */
  public static getPlatformTenantActivation({
    id,
  }: {
    /**
     * Customer whose domain activation is requested.
     */
    id: string,
  }): CancelablePromise<PlatformTenantActivationResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/activation',
      path: {
        'id': id,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Read the downstream customer's hostname delegation policy.
   * Empty suffixes and a zero limit mean self-service hostname creation is disabled. Tenant-surface feature and plan gates still apply.
   * @returns PlatformTenantHostnamePolicyResponse Current hostname delegation policy.
   * @throws ApiError
   */
  public static getPlatformTenantHostnamePolicy({
    id,
  }: {
    /**
     * Customer whose delegated hostname policy is managed.
     */
    id: string,
  }): CancelablePromise<PlatformTenantHostnamePolicyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/hostname-policy',
      path: {
        'id': id,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Replace a downstream customer's hostname delegation policy.
   * Requires deploy:write and recent MFA. Suffixes are canonical DNS names; delegation is disabled with an empty array and a zero limit. Tenant-bound access tokens do not gain these account-owner permissions.
   * @returns PlatformTenantHostnamePolicyResponse Updated hostname delegation policy.
   * @throws ApiError
   */
  public static setPlatformTenantHostnamePolicy({
    id,
    requestBody,
  }: {
    /**
     * Customer whose delegated hostname policy is managed.
     */
    id: string,
    requestBody: SetPlatformTenantHostnamePolicyRequest,
  }): CancelablePromise<PlatformTenantHostnamePolicyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/account/platform-tenants/{id}/hostname-policy',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        404: `code: not_found`,
        422: `Invalid suffixes or hostname limit.`,
      },
    });
  }
  /**
   * Read a customer's delegated credential policy.
   * An empty scope list and zero per-consumer limit leave tenant self-service credential management disabled.
   * @returns PlatformTenantCredentialPolicyResponse Current credential delegation policy.
   * @throws ApiError
   */
  public static getPlatformTenantCredentialPolicy({
    id,
  }: {
    /**
     * Platform tenant whose downstream credential delegation policy is managed.
     */
    id: string,
  }): CancelablePromise<PlatformTenantCredentialPolicyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/credential-policy',
      path: {
        'id': id,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Replace a customer's delegated credential policy.
   * Requires deploy:write and recent MFA. Delegated scopes are limited to read, write, and admin; zero keys per consumer is only valid with an empty scope list.
   * @returns PlatformTenantCredentialPolicyResponse Updated credential delegation policy.
   * @throws ApiError
   */
  public static setPlatformTenantCredentialPolicy({
    id,
    requestBody,
  }: {
    /**
     * Platform tenant whose downstream credential delegation policy is managed.
     */
    id: string,
    requestBody: SetPlatformTenantCredentialPolicyRequest,
  }): CancelablePromise<PlatformTenantCredentialPolicyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/account/platform-tenants/{id}/credential-policy',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        404: `code: not_found`,
        422: `Invalid scope set or per-consumer limit.`,
      },
    });
  }
  /**
   * Read a customer's self-service customer-provisioning policy.
   * @returns PlatformTenantConsumerProvisioningPolicyResponse Current customer-provisioning policy; absent policies are disabled.
   * @throws ApiError
   */
  public static getPlatformTenantConsumerProvisioningPolicy({
    id,
  }: {
    /**
     * Platform tenant whose downstream customer-provisioning policy is managed.
     */
    id: string,
  }): CancelablePromise<PlatformTenantConsumerProvisioningPolicyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/consumer-provisioning-policy',
      path: {
        'id': id,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Replace a customer's self-service customer-provisioning policy.
   * Requires deploy:write and recent MFA. Provisioning is disabled with enabled=false and max_consumers=0; enabled policies require a 1-100000 customer cap.
   * @returns PlatformTenantConsumerProvisioningPolicyResponse Updated customer-provisioning policy.
   * @throws ApiError
   */
  public static setPlatformTenantConsumerProvisioningPolicy({
    id,
    requestBody,
  }: {
    /**
     * Platform tenant whose downstream customer-provisioning policy is managed.
     */
    id: string,
    requestBody: SetPlatformTenantConsumerProvisioningPolicyRequest,
  }): CancelablePromise<PlatformTenantConsumerProvisioningPolicyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/account/platform-tenants/{id}/consumer-provisioning-policy',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        404: `code: not_found`,
        422: `Invalid enablement and customer-cap combination.`,
      },
    });
  }
  /**
   * Read cross-app customer request admission ceilings and counters.
   * @returns PlatformTenantRequestBudgetResponse Current policy and UTC-window admitted-request counters.
   * @throws ApiError
   */
  public static getPlatformTenantRequestBudget({
    id,
  }: {
    /**
     * Customer whose shared admission budget is managed.
     */
    id: string,
  }): CancelablePromise<PlatformTenantRequestBudgetResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/request-budget',
      path: {
        'id': id,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Set cross-app customer request admission ceilings.
   * Zero disables a ceiling. The shared counter is authoritative across gateway replicas; configured admission fails closed if it is unavailable. These are admitted-request counts, not billed usage or a money cap.
   * @returns PlatformTenantRequestBudgetResponse Updated policy and current counters.
   * @throws ApiError
   */
  public static setPlatformTenantRequestBudget({
    id,
    requestBody,
  }: {
    /**
     * Customer whose shared admission budget is managed.
     */
    id: string,
    requestBody: SetPlatformTenantRequestBudgetRequest,
  }): CancelablePromise<PlatformTenantRequestBudgetResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/account/platform-tenants/{id}/request-budget',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * List immutable customer prices applied across linked apps.
   * @returns PlatformTenantRateCardListResponse Tenant tariff history ordered by effective minute.
   * @throws ApiError
   */
  public static listPlatformTenantRateCards({
    id,
  }: {
    /**
     * Customer whose cross-app commercial tariff is managed.
     */
    id: string,
  }): CancelablePromise<PlatformTenantRateCardListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/rate-cards',
      path: {
        'id': id,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Set an immutable cross-app customer price.
   * Appends a version that overrides app-level prices for this tenant from its effective UTC minute. Before the first tenant version takes effect, statement pricing falls back to each app's rate card. A tenant can use only one currency; finalized statement revisions are never rewritten.
   * @returns PlatformTenantRateCardResponse New immutable tenant rate-card version.
   * @throws ApiError
   */
  public static createPlatformTenantRateCard({
    id,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Customer whose cross-app commercial tariff is managed.
     */
    id: string,
    requestBody: CreatePlatformTenantRateCardRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<PlatformTenantRateCardResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/{id}/rate-cards',
      path: {
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * Read a tenant's free trial.
   * @returns PlatformTenantTrialResponse The tenant's trial.
   * @throws ApiError
   */
  public static getPlatformTenantTrial({
    id,
  }: {
    /**
     * Tenant whose free trial is read or changed.
     */
    id: string,
  }): CancelablePromise<PlatformTenantTrialResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/trial',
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
   * Start a tenant's one free trial, or move the end of a running one.
   * The tenant's usage in the trial is priced at zero and consumes no
   * included units, and a month that starts during it has no base fee or
   * minimum. A new trial starts at the next UTC minute; a running trial's
   * end can move, never before the next minute. A tenant whose trial has
   * ended cannot get another (409).
   *
   * @returns PlatformTenantTrialResponse The tenant's stored trial.
   * @throws ApiError
   */
  public static putPlatformTenantTrial({
    id,
    requestBody,
  }: {
    /**
     * Tenant whose free trial is read or changed.
     */
    id: string,
    requestBody: PutAPIConsumerTrialRequest,
  }): CancelablePromise<PlatformTenantTrialResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/account/platform-tenants/{id}/trial',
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
        422: `Invalid tenant trial length or end.`,
      },
    });
  }
  /**
   * End a tenant's running trial at the next minute.
   * @returns void
   * @throws ApiError
   */
  public static endPlatformTenantTrial({
    id,
  }: {
    /**
     * Tenant whose free trial is read or changed.
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/account/platform-tenants/{id}/trial',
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
   * List a tenant's prepaid credit grants, newest first, with the usable balance per currency.
   * @returns PlatformTenantCreditListResponse The tenant's grants and balances.
   * @throws ApiError
   */
  public static listPlatformTenantCredits({
    id,
  }: {
    /**
     * Tenant whose prepaid credit is listed or granted.
     */
    id: string,
  }): CancelablePromise<PlatformTenantCreditListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/credits',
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
   * Grant a tenant prepaid credit that pays its statements across all of its apps.
   * Finalized tenant statements in the credit's currency draw it down,
   * the grant that expires first before grants that never expire, in the
   * same transaction that finalizes them. The
   * statement's credit_applied_millicents records the draw and invoice
   * exports bill amount_due_millicents. Credit never pays more than a
   * statement's amount. A tenant holds at most 100 grants with credit
   * left.
   *
   * @returns PlatformTenantCreditResponse The tenant's new grant.
   * @throws ApiError
   */
  public static createPlatformTenantCredit({
    id,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Tenant whose prepaid credit is listed or granted.
     */
    id: string,
    requestBody: CreateAPIConsumerCreditRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<PlatformTenantCreditResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/{id}/credits',
      path: {
        'id': id,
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
        409: `The tenant already holds 100 grants with credit left.`,
        422: `Invalid tenant credit currency, amount, note or expiry.`,
      },
    });
  }
  /**
   * Void what is left of a tenant credit grant; credit already applied stays applied.
   * @returns PlatformTenantCreditResponse The voided tenant grant.
   * @throws ApiError
   */
  public static voidPlatformTenantCredit({
    id,
    creditId,
  }: {
    /**
     * Tenant that holds the credit.
     */
    id: string,
    /**
     * Tenant credit grant to void.
     */
    creditId: string,
  }): CancelablePromise<PlatformTenantCreditResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/account/platform-tenants/{id}/credits/{credit_id}',
      path: {
        'id': id,
        'credit_id': creditId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Read a tenant's monthly spend cap and its last check.
   * @returns PlatformTenantSpendCapResponse The tenant's cap and whether it is reached this month.
   * @throws ApiError
   */
  public static getPlatformTenantSpendCap({
    id,
  }: {
    /**
     * Tenant whose monthly spend is capped.
     */
    id: string,
  }): CancelablePromise<PlatformTenantSpendCapResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/spend-cap',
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
   * Set a tenant's monthly spend cap across all of its apps.
   * Once the month's amount due passes the cap, the gateway answers every
   * request attributed to the tenant with 402 `tenant_spend_cap_reached`
   * until the month ends, the cap rises or credit is added. The amount
   * due is the tenant's usage for the month to date priced like a
   * statement, without monthly fees, minus usable prepaid credit. The API
   * checks it every minute and at once when the cap or credit changes, so
   * a tenant can overshoot by about two minutes of traffic. A zero cap
   * allows prepaid usage only.
   *
   * @returns PlatformTenantSpendCapResponse The tenant's stored cap, checked at once.
   * @throws ApiError
   */
  public static putPlatformTenantSpendCap({
    id,
    requestBody,
  }: {
    /**
     * Tenant whose monthly spend is capped.
     */
    id: string,
    requestBody: PutAPIConsumerSpendCapRequest,
  }): CancelablePromise<PlatformTenantSpendCapResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/account/platform-tenants/{id}/spend-cap',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        422: `Invalid tenant cap currency or amount.`,
      },
    });
  }
  /**
   * Remove a tenant's spend cap.
   * @returns void
   * @throws ApiError
   */
  public static deletePlatformTenantSpendCap({
    id,
  }: {
    /**
     * Tenant whose monthly spend is capped.
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/account/platform-tenants/{id}/spend-cap',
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
   * Read the account's overdue-invoice rule for tenants.
   * @returns PlatformTenantBillingPolicyResponse The account's tenant overdue rule.
   * @throws ApiError
   */
  public static getPlatformTenantBillingPolicy(): CancelablePromise<PlatformTenantBillingPolicyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenant-billing-policy',
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Refuse tenants whose exported invoice is unpaid some days after its due date.
   * Every 5 minutes the API places a hold on each tenant whose exported
   * invoice is open or uncollectible with an amount left at least
   * block_overdue_after_days past its due date, and lifts holds that no
   * longer apply. The gateway answers every request of a held tenant
   * (its consumers, surfaces and JWT rules) with 402
   * `tenant_invoice_overdue`.
   *
   * @returns PlatformTenantBillingPolicyResponse The account's stored tenant rule.
   * @throws ApiError
   */
  public static putPlatformTenantBillingPolicy({
    requestBody,
  }: {
    requestBody: PutAPIConsumerBillingPolicyRequest,
  }): CancelablePromise<PlatformTenantBillingPolicyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/account/platform-tenant-billing-policy',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        422: `block_overdue_after_days is outside 0 to 365.`,
      },
    });
  }
  /**
   * Remove the account's tenant overdue rule; holds lift at the next check.
   * @returns void
   * @throws ApiError
   */
  public static deletePlatformTenantBillingPolicy(): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/account/platform-tenant-billing-policy',
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * List the tenants the gateway refuses because of an overdue invoice.
   * @returns PlatformTenantOverdueHoldListResponse The account's held tenants, oldest due date first.
   * @throws ApiError
   */
  public static listPlatformTenantOverdueHolds(): CancelablePromise<PlatformTenantOverdueHoldListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenant-overdue-holds',
      errors: {
        401: `code: unauthorized`,
      },
    });
  }
  /**
   * List the account's tenant plans by name.
   * @returns PlatformTenantPlanListResponse The account's tenant plans.
   * @throws ApiError
   */
  public static listPlatformTenantPlans(): CancelablePromise<PlatformTenantPlanListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenant-plans',
      errors: {
        401: `code: unauthorized`,
      },
    });
  }
  /**
   * Create a reusable tenant plan of rate card terms and a request budget.
   * An account keeps at most 100 tenant plans. A plan changes no tenant until it is assigned.
   * @returns PlatformTenantPlanResponse The new tenant plan.
   * @throws ApiError
   */
  public static createPlatformTenantPlan({
    requestBody,
    idempotencyKey,
  }: {
    requestBody: PlatformTenantPlanRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<PlatformTenantPlanResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenant-plans',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        409: `code: conflict`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * Read one tenant plan.
   * @returns PlatformTenantPlanResponse The plan.
   * @throws ApiError
   */
  public static getPlatformTenantPlan({
    planId,
  }: {
    /**
     * Tenant plan to read or replace.
     */
    planId: string,
  }): CancelablePromise<PlatformTenantPlanResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenant-plans/{plan_id}',
      path: {
        'plan_id': planId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Replace a tenant plan's name and terms.
   * Tenants already on the plan keep their rate card and budget until the plan is assigned to them again.
   * @returns PlatformTenantPlanResponse The updated tenant plan.
   * @throws ApiError
   */
  public static updatePlatformTenantPlan({
    planId,
    requestBody,
  }: {
    /**
     * Tenant plan to read or replace.
     */
    planId: string,
    requestBody: PlatformTenantPlanRequest,
  }): CancelablePromise<PlatformTenantPlanResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/account/platform-tenant-plans/{plan_id}',
      path: {
        'plan_id': planId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * List the account's plan features by key.
   * @returns PlatformTenantFeatureListResponse The feature catalog, with the plans that list each feature.
   * @throws ApiError
   */
  public static listPlatformTenantFeatures(): CancelablePromise<PlatformTenantFeatureListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenant-features',
      errors: {
        401: `code: unauthorized`,
      },
    });
  }
  /**
   * Add a named feature that tenant plans can include.
   * An account keeps at most 50 features. The key never changes; plans, feature
   * routes and grants refer to it.
   *
   * @returns PlatformTenantFeatureResponse The new feature.
   * @throws ApiError
   */
  public static createPlatformTenantFeature({
    requestBody,
    idempotencyKey,
  }: {
    requestBody: CreatePlatformTenantFeatureRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<PlatformTenantFeatureResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenant-features',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        409: `code: conflict`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * Change a feature's display name.
   * @returns PlatformTenantFeatureResponse The renamed feature.
   * @throws ApiError
   */
  public static renamePlatformTenantFeature({
    key,
    requestBody,
  }: {
    /**
     * Key of the feature to rename or delete.
     */
    key: string,
    requestBody: RenamePlatformTenantFeatureRequest,
  }): CancelablePromise<PlatformTenantFeatureResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/account/platform-tenant-features/{key}',
      path: {
        'key': key,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * Delete a feature and the grants of it.
   * A feature that a plan or a feature route names answers
   * `409 platform_tenant_feature_in_use`. A deleted app keeps its feature routes
   * until it is purged.
   *
   * @returns void
   * @throws ApiError
   */
  public static deletePlatformTenantFeature({
    key,
  }: {
    /**
     * Key of the feature to rename or delete.
     */
    key: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/account/platform-tenant-features/{key}',
      path: {
        'key': key,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * List the app's feature routes by path.
   * @returns PlatformTenantFeatureRouteListResponse The app's feature routes.
   * @throws ApiError
   */
  public static listPlatformTenantFeatureRoutes({
    slug,
  }: {
    /**
     * App whose feature routes are listed or added.
     */
    slug: string,
  }): CancelablePromise<PlatformTenantFeatureRouteListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/tenant-feature-routes',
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
   * Make the app's requests on a path need a plan feature.
   * A request must satisfy every feature route that matches it. An app keeps at
   * most 100. The response names the plans whose customers still pass, because
   * they do not list features. A feature route is not authentication: it does not
   * refuse a request without a verified customer.
   *
   * @returns CreatePlatformTenantFeatureRouteResponse The new feature route, with warnings.
   * @throws ApiError
   */
  public static createPlatformTenantFeatureRoute({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App whose feature routes are listed or added.
     */
    slug: string,
    requestBody: CreatePlatformTenantFeatureRouteRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<CreatePlatformTenantFeatureRouteResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/tenant-feature-routes',
      path: {
        'slug': slug,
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
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * Delete a feature route.
   * @returns void
   * @throws ApiError
   */
  public static deletePlatformTenantFeatureRoute({
    slug,
    routeId,
  }: {
    /**
     * App the feature route belongs to.
     */
    slug: string,
    /**
     * Feature route to delete.
     */
    routeId: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/tenant-feature-routes/{route_id}',
      path: {
        'slug': slug,
        'route_id': routeId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Read which features a tenant has now, and why.
   * A tenant has the features of its plan in effect and those granted to it.
   * Without a plan in effect, or on a plan without a feature list, it has every
   * feature.
   *
   * @returns PlatformTenantFeaturesResponse The tenant's features and grants.
   * @throws ApiError
   */
  public static getPlatformTenantFeatures({
    id,
  }: {
    /**
     * Tenant whose features are read.
     */
    id: string,
  }): CancelablePromise<PlatformTenantFeaturesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/features',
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
   * Give a tenant a feature outside its plan.
   * Replaces an earlier grant of the same feature. The grant outlives plan
   * changes and ends at `expires_at` when set.
   *
   * @returns PlatformTenantFeatureGrantResponse The grant.
   * @throws ApiError
   */
  public static grantPlatformTenantFeature({
    id,
    key,
    requestBody,
  }: {
    /**
     * Tenant the feature is granted to.
     */
    id: string,
    /**
     * Key of the granted feature.
     */
    key: string,
    requestBody: GrantPlatformTenantFeatureRequest,
  }): CancelablePromise<PlatformTenantFeatureGrantResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/account/platform-tenants/{id}/feature-grants/{key}',
      path: {
        'id': id,
        'key': key,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * Remove a tenant's grant of a feature.
   * @returns void
   * @throws ApiError
   */
  public static revokePlatformTenantFeature({
    id,
    key,
  }: {
    /**
     * Tenant the feature is granted to.
     */
    id: string,
    /**
     * Key of the granted feature.
     */
    key: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/account/platform-tenants/{id}/feature-grants/{key}',
      path: {
        'id': id,
        'key': key,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * List a tenant's plan assignments, newest first.
   * @returns PlatformTenantPlanAssignmentListResponse The tenant's assignments.
   * @throws ApiError
   */
  public static listPlatformTenantPlanAssignments({
    id,
  }: {
    /**
     * Tenant whose plan is assigned or listed.
     */
    id: string,
  }): CancelablePromise<PlatformTenantPlanAssignmentListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/plan-assignments',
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
   * Move a tenant onto a plan from the next minute.
   * Creates the tenant's rate card version from the plan's terms,
   * effective the next UTC minute, and sets the plan's request budget at
   * once when the plan has one. The tenant's existing currency must match
   * the plan's.
   *
   * @returns PlatformTenantPlanAssignmentResponse The assignment and the rate card it created.
   * @throws ApiError
   */
  public static assignPlatformTenantPlan({
    id,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Tenant whose plan is assigned or listed.
     */
    id: string,
    requestBody: AssignPlatformTenantPlanRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<PlatformTenantPlanAssignmentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/{id}/plan-assignments',
      path: {
        'id': id,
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
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * Mint a link to the tenant's hosted plan page.
   * The link is valid for 24 hours and lets whoever holds it change the
   * tenant's plan among the offered ones. The url is empty when the
   * tenant cannot change its plan.
   *
   * @returns PlatformTenantUpgradeLinkResponse The link, or an empty url.
   * @throws ApiError
   */
  public static mintPlatformTenantUpgradeLink({
    id,
  }: {
    /**
     * Tenant the link is for.
     */
    id: string,
  }): CancelablePromise<PlatformTenantUpgradeLinkResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/{id}/upgrade-link',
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
   * Read durable cross-app usage for linked consumers.
   * Raw usage only; app-specific rate cards and invoices are not aggregated.
   * @returns PlatformTenantUsageResponse Usage for the requested bounded UTC window.
   * @throws ApiError
   */
  public static getPlatformTenantUsage({
    id,
    since,
    until,
  }: {
    /**
     * Customer whose linked app usage is requested.
     */
    id: string,
    /**
     * Inclusive UTC start of the usage window, snapped to midnight.
     */
    since?: string,
    /**
     * Exclusive UTC end of the usage window, snapped to midnight. Defaults to the next UTC midnight, so today is included.
     */
    until?: string,
  }): CancelablePromise<PlatformTenantUsageResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/usage',
      path: {
        'id': id,
      },
      query: {
        'since': since,
        'until': until,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Read retained request-debugger evidence across a platform tenant's apps.
   * This plan-gated support view returns only bounded debugger evidence carrying request-time tenant attribution. It is sampled/retained evidence, not a complete request ledger or billing source of truth. Bodies, headers, and credentials are never returned.
   * @returns PlatformTenantActivityResponse One bounded page of observed request telemetry; represented request counts are weighted by collapsed rows.
   * @throws ApiError
   */
  public static listPlatformTenantActivity({
    id,
    since,
    appId,
    status,
    limit = 100,
    cursor,
  }: {
    /**
     * Platform tenant whose cross-app request evidence is requested.
     */
    id: string,
    /**
     * Positive duration such as 30m, 24h, or 3d; defaults to 24h and is clamped to plan retention.
     */
    since?: string,
    /**
     * Restrict to one app UUID; results remain scoped to this tenant's request-time attribution.
     */
    appId?: string,
    /**
     * Restrict to one HTTP response status.
     */
    status?: number,
    /**
     * Maximum rows in this page.
     */
    limit?: number,
    /**
     * Opaque cursor from the previous page; it pins the time window and filters.
     */
    cursor?: string,
  }): CancelablePromise<PlatformTenantActivityResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/activity',
      path: {
        'id': id,
      },
      query: {
        'since': since,
        'app_id': appId,
        'status': status,
        'limit': limit,
        'cursor': cursor,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * List revisions of a customer's cross-app usage statement for one period.
   * @returns PlatformTenantStatementListResponse Immutable statement revisions, oldest first.
   * @throws ApiError
   */
  public static listPlatformTenantStatements({
    id,
    periodStart,
    periodEnd,
  }: {
    /**
     * Platform tenant whose cross-app statements are requested.
     */
    id: string,
    /**
     * Inclusive UTC-minute start of the statement period.
     */
    periodStart: string,
    /**
     * Exclusive UTC-minute end of the statement period.
     */
    periodEnd: string,
  }): CancelablePromise<PlatformTenantStatementListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/usage-statements',
      path: {
        'id': id,
      },
      query: {
        'period_start': periodStart,
        'period_end': periodEnd,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Snapshot tenant-attributed usage across apps or create a late-usage adjustment.
   * For each usage minute, an effective tenant-wide rate card takes precedence over the app's rate card; before the tenant's first effective card, app pricing remains the fallback. Public invoice lines are grouped by app, attributed source, and effective price source, while exact minute coverage remains private for additive revisions. A draft replays unchanged. After finalization, new units create the next revision; no new units replay the latest revision. Mixed effective currencies are rejected.
   * @returns PlatformTenantStatementResponse Existing draft or latest unchanged revision.
   * @throws ApiError
   */
  public static createPlatformTenantStatement({
    id,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Platform tenant whose cross-app statements are requested.
     */
    id: string,
    requestBody: CreateAPIConsumerUsageStatementRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<PlatformTenantStatementResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/{id}/usage-statements',
      path: {
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Read an immutable cross-app statement revision.
   * @returns PlatformTenantStatementResponse Statement snapshot.
   * @throws ApiError
   */
  public static getPlatformTenantStatement({
    id,
    statementId,
  }: {
    /**
     * Platform tenant owning the statement.
     */
    id: string,
    /**
     * Immutable cross-app statement revision UUID.
     */
    statementId: string,
  }): CancelablePromise<PlatformTenantStatementResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/usage-statements/{statement_id}',
      path: {
        'id': id,
        'statement_id': statementId,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Finalize a fully priced, single-currency statement revision.
   * @returns PlatformTenantStatementResponse Finalized statement.
   * @throws ApiError
   */
  public static finalizePlatformTenantStatement({
    id,
    statementId,
    idempotencyKey,
  }: {
    /**
     * Platform tenant whose statement revision is finalized.
     */
    id: string,
    /**
     * Statement revision to finalize.
     */
    statementId: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<PlatformTenantStatementResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/{id}/usage-statements/{statement_id}/finalize',
      path: {
        'id': id,
        'statement_id': statementId,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      errors: {
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Read the immutable external billing receipt.
   * @returns PlatformTenantStatementHandoffResponse Handoff receipt.
   * @throws ApiError
   */
  public static getPlatformTenantStatementHandoff({
    id,
    statementId,
  }: {
    /**
     * Platform tenant whose external billing receipt is requested.
     */
    id: string,
    /**
     * Finalized statement revision to hand off.
     */
    statementId: string,
  }): CancelablePromise<PlatformTenantStatementHandoffResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/usage-statements/{statement_id}/handoff',
      path: {
        'id': id,
        'statement_id': statementId,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Record one provider-neutral external billing handoff.
   * Rejects consumer windows already claimed by overlapping app-local statements. Adjustment revisions for this exact tenant and period may each be handed off once.
   * @returns PlatformTenantStatementHandoffResponse Existing identical handoff receipt.
   * @throws ApiError
   */
  public static claimPlatformTenantStatement({
    id,
    statementId,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Platform tenant whose external billing receipt is requested.
     */
    id: string,
    /**
     * Finalized statement revision to hand off.
     */
    statementId: string,
    requestBody: ClaimAPIConsumerUsageStatementRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<PlatformTenantStatementHandoffResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/{id}/usage-statements/{statement_id}/handoff',
      path: {
        'id': id,
        'statement_id': statementId,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Read the platform tenant statement's invoice export.
   * @returns StatementInvoiceExportResponse The platform tenant statement's export.
   * @throws ApiError
   */
  public static getPlatformTenantStatementInvoice({
    id,
    statementId,
  }: {
    /**
     * Platform tenant whose statement is exported.
     */
    id: string,
    /**
     * Finalized cross-app statement revision to export.
     */
    statementId: string,
  }): CancelablePromise<StatementInvoiceExportResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/usage-statements/{statement_id}/invoice',
      path: {
        'id': id,
        'statement_id': statementId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Export a finalized platform tenant statement as an invoice in Stripe, Paddle or Lago.
   * Exports one finalized platform tenant statement revision to the
   * provider in the body (default stripe; connect it with
   * PUT /v1/account/billing-connections/{provider}).
   * The connection's collection mode decides whether the
   * provider keeps a draft, sends it or charges it. Items are one per rate
   * card and unit price plus a rounding item, so the invoice equals the
   * statement total rounded to the currency's minor unit; Paddle and Lago
   * receive one summary item when a line is negative. On success the
   * statement's handoff records the provider invoice ID. Retrying after a
   * failure resumes the same invoice; repeating a completed export returns
   * it. A statement exports to one provider only. Another attempt still
   * exporting it answers 409 `statement_invoice_export_in_progress`, and an
   * export the provider refused before creating an invoice can be retried
   * with another customer or provider. Currencies with
   * up to three decimal places; Paddle allows USD, EUR
   * and GBP.
   *
   * @returns StatementInvoiceExportResponse The completed platform tenant statement export.
   * @throws ApiError
   */
  public static exportPlatformTenantStatementInvoice({
    id,
    statementId,
    idempotencyKey,
    requestBody,
  }: {
    /**
     * Platform tenant whose statement is exported.
     */
    id: string,
    /**
     * Finalized cross-app statement revision to export.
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
      url: '/v1/account/platform-tenants/{id}/usage-statements/{statement_id}/invoice',
      path: {
        'id': id,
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
        422: `The platform tenant statement or customer cannot be invoiced, or the provider rejected the request.`,
        502: `The provider could not be reached (\`billing_provider_unavailable\`); retry to resume the platform tenant statement export.`,
        503: `The provider could not be reached (\`billing_provider_unavailable\`); retry to resume the platform tenant statement export. Sent as 503 by the public edge.`,
      },
    });
  }
  /**
   * List a platform tenant's statement event receivers.
   * @returns PlatformTenantWebhookListResponse Tenant-scoped webhook subscriptions.
   * @throws ApiError
   */
  public static listPlatformTenantWebhooks({
    id,
  }: {
    /**
     * Platform tenant whose billing event receiver is managed.
     */
    id: string,
  }): CancelablePromise<PlatformTenantWebhookListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/webhooks',
      path: {
        'id': id,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Subscribe to finalized cross-app tenant statements.
   * Creates a signed, retryable receiver scoped to this tenant. Finalization is durably enqueued with the statement transition; one delivery is created per statement revision.
   * @returns PlatformTenantWebhookResponse Receiver created. The plaintext secret is not returned.
   * @throws ApiError
   */
  public static createPlatformTenantWebhook({
    id,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Platform tenant whose billing event receiver is managed.
     */
    id: string,
    requestBody: CreatePlatformTenantWebhookRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<PlatformTenantWebhookResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/{id}/webhooks',
      path: {
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Read a tenant webhook subscription.
   * @returns PlatformTenantWebhookResponse Subscription metadata; the secret remains masked.
   * @throws ApiError
   */
  public static getPlatformTenantWebhook({
    id,
    webhookId,
  }: {
    /**
     * Tenant that owns the subscription being inspected or changed.
     */
    id: string,
    /**
     * Tenant-scoped webhook subscription to inspect or change.
     */
    webhookId: string,
  }): CancelablePromise<PlatformTenantWebhookResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/webhooks/{webhook_id}',
      path: {
        'id': id,
        'webhook_id': webhookId,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Update a tenant webhook destination or delivery policy.
   * @returns PlatformTenantWebhookResponse Updated subscription metadata.
   * @throws ApiError
   */
  public static updatePlatformTenantWebhook({
    id,
    webhookId,
    requestBody,
  }: {
    /**
     * Tenant that owns the subscription being inspected or changed.
     */
    id: string,
    /**
     * Tenant-scoped webhook subscription to inspect or change.
     */
    webhookId: string,
    requestBody: UpdatePlatformTenantWebhookRequest,
  }): CancelablePromise<PlatformTenantWebhookResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/account/platform-tenants/{id}/webhooks/{webhook_id}',
      path: {
        'id': id,
        'webhook_id': webhookId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Delete a tenant webhook and its remaining delivery history.
   * @returns void
   * @throws ApiError
   */
  public static deletePlatformTenantWebhook({
    id,
    webhookId,
  }: {
    /**
     * Tenant that owns the subscription being inspected or changed.
     */
    id: string,
    /**
     * Tenant-scoped webhook subscription to inspect or change.
     */
    webhookId: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/account/platform-tenants/{id}/webhooks/{webhook_id}',
      path: {
        'id': id,
        'webhook_id': webhookId,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Rotate the signing secret for a tenant webhook.
   * @returns RotateAppWebhookSecretResponse Secret rotated; plaintext is not returned.
   * @throws ApiError
   */
  public static rotatePlatformTenantWebhookSecret({
    id,
    webhookId,
    requestBody,
  }: {
    /**
     * Tenant context used to authorize secret rotation.
     */
    id: string,
    /**
     * Subscription whose signing secret is rotated.
     */
    webhookId: string,
    requestBody: RotateAppWebhookSecretRequest,
  }): CancelablePromise<RotateAppWebhookSecretResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/{id}/webhooks/{webhook_id}/rotate-secret',
      path: {
        'id': id,
        'webhook_id': webhookId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Inspect tenant statement webhook deliveries.
   * @returns AppWebhookDeliveryListResponse Durable delivery history, newest first.
   * @throws ApiError
   */
  public static listPlatformTenantWebhookDeliveries({
    id,
    webhookId,
    pageSize = 50,
    pageToken,
  }: {
    /**
     * Tenant context used to scope delivery history.
     */
    id: string,
    /**
     * Subscription whose delivery attempts are listed.
     */
    webhookId: string,
    /**
     * Maximum number of delivery rows to return, from 1 to 100.
     */
    pageSize?: number,
    /**
     * Opaque cursor returned by the previous page.
     */
    pageToken?: string,
  }): CancelablePromise<AppWebhookDeliveryListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/webhooks/{webhook_id}/deliveries',
      path: {
        'id': id,
        'webhook_id': webhookId,
      },
      query: {
        'page_size': pageSize,
        'page_token': pageToken,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Retry one dead tenant webhook delivery.
   * @returns AppWebhookRetryDeliveryResponse Delivery requeued.
   * @throws ApiError
   */
  public static retryPlatformTenantWebhookDelivery({
    id,
    webhookId,
    did,
  }: {
    /**
     * Tenant context used to authorize delivery replay.
     */
    id: string,
    /**
     * Subscription that owns the delivery to replay.
     */
    webhookId: string,
    /**
     * Dead delivery to retry.
     */
    did: string,
  }): CancelablePromise<AppWebhookRetryDeliveryResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/{id}/webhooks/{webhook_id}/deliveries/{did}/retry',
      path: {
        'id': id,
        'webhook_id': webhookId,
        'did': did,
      },
      errors: {
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Inspect completed attempts for one tenant webhook delivery.
   * @returns AppWebhookDeliveryAttemptListResponse Tenant delivery attempt history, newest first.
   * @throws ApiError
   */
  public static listPlatformTenantWebhookDeliveryAttempts({
    id,
    webhookId,
    did,
    pageSize = 50,
    pageToken,
  }: {
    /**
     * Tenant context used to authorize attempt inspection.
     */
    id: string,
    /**
     * Tenant webhook that owns this attempt history.
     */
    webhookId: string,
    /**
     * Tenant webhook delivery to inspect.
     */
    did: string,
    /**
     * Maximum tenant attempt records per page.
     */
    pageSize?: number,
    /**
     * Cursor returned by the preceding tenant attempt page.
     */
    pageToken?: string,
  }): CancelablePromise<AppWebhookDeliveryAttemptListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/webhooks/{webhook_id}/deliveries/{did}/attempts',
      path: {
        'id': id,
        'webhook_id': webhookId,
        'did': did,
      },
      query: {
        'page_size': pageSize,
        'page_token': pageToken,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Read the tenant webhook's delivery queue health.
   * @returns AppWebhookDeliveryHealthResponse Current tenant webhook delivery health.
   * @throws ApiError
   */
  public static getPlatformTenantWebhookDeliveryHealth({
    id,
    webhookId,
  }: {
    /**
     * Tenant whose webhook health is requested.
     */
    id: string,
    /**
     * Tenant webhook to inspect.
     */
    webhookId: string,
  }): CancelablePromise<AppWebhookDeliveryHealthResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/webhooks/{webhook_id}/health',
      path: {
        'id': id,
        'webhook_id': webhookId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * List metadata for a customer's linked consumer keys across apps.
   * @returns PlatformTenantCredentialsResponse Metadata only; plaintext credentials are never returned.
   * @throws ApiError
   */
  public static listPlatformTenantCredentials({
    id,
    limit = 100,
    offset,
  }: {
    /**
     * Platform tenant whose credential metadata is requested.
     */
    id: string,
    /**
     * Maximum number of keys to return.
     */
    limit?: number,
    /**
     * Number of keys to skip.
     */
    offset?: number,
  }): CancelablePromise<PlatformTenantCredentialsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/credentials',
      path: {
        'id': id,
      },
      query: {
        'limit': limit,
        'offset': offset,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Atomically issue or rotate client-generated customer credentials across apps.
   * Send only a random key's prefix and SHA-256 hash, never its plaintext. Save plaintext securely before submission. Replaying an identical bundle is safe; revocations and additions commit together. This endpoint never returns plaintext, even on creation.
   * @returns ApplyPlatformTenantCredentialsResponse Planned or applied credential changes.
   * @throws ApiError
   */
  public static applyPlatformTenantCredentials({
    id,
    requestBody,
  }: {
    /**
     * Platform tenant whose linked consumers receive credentials.
     */
    id: string,
    requestBody: ApplyPlatformTenantCredentialsRequest,
  }): CancelablePromise<ApplyPlatformTenantCredentialsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/{id}/credentials/apply',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * List metadata for downstream tenant access tokens.
   * @returns PlatformTenantAccessTokenListResponse Metadata only; token plaintext is never returned by listing.
   * @throws ApiError
   */
  public static listPlatformTenantAccessTokens({
    id,
  }: {
    /**
     * Platform tenant receiving the downstream self-service token.
     */
    id: string,
  }): CancelablePromise<PlatformTenantAccessTokenListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}/access-tokens',
      path: {
        'id': id,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Mint a tenant-bound, explicitly scoped self-service credential.
   * The bearer is scoped to exactly one downstream tenant and supports only its explicit self-service scopes. Credential management additionally requires the owner to enable a scope allowlist and per-consumer key cap. It expires within 365 days and is returned once. Account-wide API-key creation cannot mint these special tenant scopes. This endpoint does not cache plaintext for Idempotency-Key retries; after a lost response, list token metadata and create a replacement under a new name.
   * @returns CreatePlatformTenantAccessTokenResponse Token metadata and one-time plaintext bearer. Store the token securely; it cannot be retrieved later.
   * @throws ApiError
   */
  public static createPlatformTenantAccessToken({
    id,
    requestBody,
  }: {
    /**
     * Platform tenant receiving the downstream self-service token.
     */
    id: string,
    requestBody: CreatePlatformTenantAccessTokenRequest,
  }): CancelablePromise<CreatePlatformTenantAccessTokenResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/{id}/access-tokens',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * Revoke a downstream tenant access token.
   * @returns PlatformTenantAccessTokenResponse Revoked token metadata; plaintext is never returned.
   * @throws ApiError
   */
  public static revokePlatformTenantAccessToken({
    id,
    tokenId,
  }: {
    /**
     * Platform tenant that owns the access token.
     */
    id: string,
    /**
     * Access token to revoke.
     */
    tokenId: string,
  }): CancelablePromise<PlatformTenantAccessTokenResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/account/platform-tenants/{id}/access-tokens/{token_id}',
      path: {
        'id': id,
        'token_id': tokenId,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Read this tenant's own redacted activation snapshot.
   * Requires a tenant-bound access token with platform_tenant:activation:read. The tenant is derived from the bearer; callers cannot select another tenant. The snapshot includes only safe latest-deployment status for linked surfaces; raw DNS, certificate, and deployment errors, DNS challenge tokens, app IDs, deployment IDs, and source metadata are omitted.
   * @returns PlatformTenantSelfActivationResponse Current activation state for the caller's linked surfaces.
   * @throws ApiError
   */
  public static getPlatformTenantSelfActivation(): CancelablePromise<PlatformTenantSelfActivationResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/platform-tenant-self/activation',
    });
  }
  /**
   * List this tenant's linked consumers for credential management.
   * Requires platform_tenant:credentials:read. The tenant is derived from the bearer. The response omits app IDs and account-owned details.
   * @returns PlatformTenantSelfConsumersResponse Linked consumer identities belonging only to the caller's tenant.
   * @throws ApiError
   */
  public static listPlatformTenantSelfConsumers(): CancelablePromise<PlatformTenantSelfConsumersResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/platform-tenant-self/consumers',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Create or replay a customer identity on a linked surface.
   * Requires a tenant-bound token with platform_tenant:consumers:manage and an owner-enabled provisioning policy. The tenant comes from the bearer; surface_id must already be linked and active. App and tenant IDs are never accepted from the request. An identical retry returns the original identity without consuming another slot.
   * @returns PlatformTenantSelfConsumerResponse Identical request replayed; the existing identity is unchanged.
   * @throws ApiError
   */
  public static createPlatformTenantSelfConsumer({
    requestBody,
  }: {
    requestBody: CreatePlatformTenantSelfConsumerRequest,
  }): CancelablePromise<PlatformTenantSelfConsumerResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/platform-tenant-self/consumers',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `Tenant is inactive or the same app already has a conflicting identity.`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * Onboard one customer across selected linked app surfaces.
   * Requires a tenant-bound token with platform_tenant:consumers:manage. The bearer supplies the tenant, while Gregale resolves each selected active, already-linked surface to its app. At most one surface per app may be selected. The batch is all-or-nothing, honors the owner's provisioning policy and tenant-wide cap, and safely replays existing identities. Set dry_run to validate and preview actions without mutation or consumer IDs.
   * @returns ApplyPlatformTenantSelfConsumersResponse Dry-run preview or exact replay with no new identities.
   * @throws ApiError
   */
  public static applyPlatformTenantSelfConsumers({
    requestBody,
  }: {
    requestBody: ApplyPlatformTenantSelfConsumersRequest,
  }): CancelablePromise<ApplyPlatformTenantSelfConsumersResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/platform-tenant-self/consumers/apply',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `Tenant is inactive or an app already has a conflicting customer identity.`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * Revoke selected customers and all of their credentials atomically.
   * Requires a tenant-bound token with platform_tenant:consumers:manage. The tenant is derived from the bearer; consumer_ids must be IDs returned by this tenant's customer listing. Every ID is validated before any change. Revocation remains available when customer provisioning is disabled or the tenant is suspended. An exact retry is safe and reports zero newly revoked keys.
   * @returns PlatformTenantSelfConsumerRevocationResponse Revoked customer identities and count of keys newly revoked by this request.
   * @throws ApiError
   */
  public static revokePlatformTenantSelfConsumers({
    requestBody,
  }: {
    requestBody: RevokePlatformTenantSelfConsumersRequest,
  }): CancelablePromise<PlatformTenantSelfConsumerRevocationResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/platform-tenant-self/consumers/revoke',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * List this tenant's linked consumer-key metadata.
   * Requires platform_tenant:credentials:read. Plaintext and hashes are never returned.
   * @returns PlatformTenantCredentialsResponse One bounded page of redacted key metadata.
   * @throws ApiError
   */
  public static listPlatformTenantSelfCredentials({
    limit = 100,
    offset,
  }: {
    /**
     * Maximum keys in this page.
     */
    limit?: number,
    /**
     * Zero-based offset for the next page.
     */
    offset?: number,
  }): CancelablePromise<PlatformTenantCredentialsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/platform-tenant-self/credentials',
      query: {
        'limit': limit,
        'offset': offset,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Reconcile this tenant's downstream consumer keys.
   * Requires platform_tenant:credentials:manage. New keys must use an owner-allowed scope and fit the owner's active-key cap; revocation remains available even after delegation is disabled. Submit only client-generated SHA-256 hashes, never plaintext. Changes are atomic, account/tenant identity comes from the bearer, and responses contain metadata only.
   * @returns ApplyPlatformTenantCredentialsResponse Credential metadata after atomic tenant-scoped reconciliation.
   * @throws ApiError
   */
  public static applyPlatformTenantSelfCredentials({
    requestBody,
  }: {
    requestBody: ApplyPlatformTenantCredentialsRequest,
  }): CancelablePromise<ApplyPlatformTenantCredentialsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/platform-tenant-self/credentials/apply',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `The owner disabled delegation, a requested scope is not permitted, or the per-consumer active-key ceiling would be exceeded.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * Request a hostname on one of the caller tenant's linked surfaces.
   * Requires platform_tenant:hostnames:manage. Hostnames must match the platform owner's delegated DNS suffix policy, remain within account/plan quotas, and pass DNS TXT ownership verification. The same request safely replays its pending challenge; the response is never cached.
   * @returns PlatformTenantSelfHostnameResponse Hostname intent accepted; DNS verification and certificate issuance are asynchronous.
   * @throws ApiError
   */
  public static createPlatformTenantSelfHostname({
    requestBody,
  }: {
    requestBody: CreatePlatformTenantSelfHostnameRequest,
  }): CancelablePromise<PlatformTenantSelfHostnameResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/platform-tenant-self/hostnames',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `Delegation may be disabled, the hostname outside policy, the tenant suspended, or the delegated cap reached.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Read this tenant's invocation status and result.
   * Requires a tenant-bound token with platform_tenant:invocations:read. Returns this customer's status and guest result without original request headers, payload or owner metadata. Foreign, unbound and missing invocations return the same 404.
   * @returns PlatformTenantInvocationResponse Current status and result for the authenticated customer.
   * @throws ApiError
   */
  public static getPlatformTenantSelfInvocation({
    id,
  }: {
    /**
     * Invocation whose status and result are requested.
     */
    id: string,
  }): CancelablePromise<PlatformTenantInvocationResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/platform-tenant-self/invocations/{id}',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Cancel this tenant's pending or dispatching invocation.
   * Requires a tenant-bound token with platform_tenant:invocations:manage. Cancels this customer's pending or dispatching invocation; repeated cancellation is safe. An already running request may finish and its side effects cannot be undone. Foreign, unbound and missing invocations return the same 404.
   * @returns PlatformTenantInvocationResponse Invocation state after the cancellation request.
   * @throws ApiError
   */
  public static cancelPlatformTenantSelfInvocation({
    id,
  }: {
    /**
     * Invocation to cancel for the authenticated customer.
     */
    id: string,
  }): CancelablePromise<PlatformTenantInvocationResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/platform-tenant-self/invocations/{id}/cancel',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Replay this tenant's failed or dead-lettered invocation.
   * Requires a tenant-bound token with platform_tenant:invocations:manage.
   * Only this customer's failed or dead-lettered unbound unkeyed work is
   * eligible. Preserves the original customer, request, deployment scope,
   * retry policy and trusted parent/root lineage. Each parent has one durable
   * child shared with account-operator replay. Repeated and concurrent
   * requests return it regardless of Idempotency-Key, including after
   * completion; further recovery targets the failed child. A pruned child
   * returns 409 invocation_replay_unavailable. Foreign, unbound and missing
   * invocations return the same 404. Current app ownership is always checked.
   *
   * @returns AsyncInvokeResponse Durable replay acceptance with a tenant-self status URL.
   * @throws ApiError
   */
  public static replayPlatformTenantSelfInvocation({
    id,
    idempotencyKey,
  }: {
    /**
     * Original failed or dead-lettered invocation to replay.
     */
    id: string,
    /**
     * Optional transport key; parent identity deduplicates across keys and account-operator requests.
     */
    idempotencyKey?: string,
  }): CancelablePromise<AsyncInvokeResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/platform-tenant-self/invocations/{id}/replay',
      path: {
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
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
   * Read this tenant's own cross-app raw usage.
   * Requires a tenant-bound access token with platform_tenant:usage:read. The credential cannot select or impersonate a different tenant.
   * @returns PlatformTenantUsageResponse This tenant's usage over the requested bounded window.
   * @throws ApiError
   */
  public static getPlatformTenantSelfUsage({
    since,
    until,
  }: {
    /**
     * Inclusive UTC-day boundary for the requested tenant usage.
     */
    since?: string,
    /**
     * Exclusive UTC-day boundary; buckets before this instant are included. Defaults to the next UTC midnight, so today is included.
     */
    until?: string,
  }): CancelablePromise<PlatformTenantUsageResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/platform-tenant-self/usage',
      query: {
        'since': since,
        'until': until,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
      },
    });
  }
  /**
   * Read this tenant's plan and the plans it may pick.
   * Requires a tenant-bound access token with platform_tenant:plan:read.
   * @returns PlatformTenantSelfPlanResponse The tenant's plan situation.
   * @throws ApiError
   */
  public static getPlatformTenantSelfPlan(): CancelablePromise<PlatformTenantSelfPlanResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/platform-tenant-self/plan',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
      },
    });
  }
  /**
   * Read which features this tenant has now.
   * Requires a tenant-bound access token with platform_tenant:plan:read.
   * Lists the features the tenant has, and those that a plan it may pick
   * would add with `allowed: false`. Other features of the provider are
   * left out.
   *
   * @returns PlatformTenantSelfFeaturesResponse The tenant's features.
   * @throws ApiError
   */
  public static getPlatformTenantSelfFeatures(): CancelablePromise<PlatformTenantSelfFeaturesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/platform-tenant-self/features',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Read this tenant's own health score.
   * Requires a tenant-bound access token with platform_tenant:health:read.
   * The score is recomputed every hour. It leaves out the owner's margin,
   * so it can be higher than the score the owner sees. A tenant that has
   * not been scored yet has band `unknown`.
   *
   * @returns PlatformTenantSelfHealthResponse The tenant's score, band and reasons.
   * @throws ApiError
   */
  public static getPlatformTenantSelfHealth(): CancelablePromise<PlatformTenantSelfHealthResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/platform-tenant-self/health',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Move this tenant to an offered plan.
   * Requires a tenant-bound access token with platform_tenant:plan:manage.
   * A bigger plan applies from the next minute with prorated monthly
   * fees; a smaller one from the next UTC month. At most 10 changes per
   * UTC day.
   *
   * @returns PlatformTenantSelfPlanChange The change made.
   * @throws ApiError
   */
  public static changePlatformTenantSelfPlan({
    requestBody,
  }: {
    requestBody: PlatformTenantSelfPlanChangeRequest,
  }): CancelablePromise<PlatformTenantSelfPlanChange> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/platform-tenant-self/plan-changes',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        409: `The plan is not offered, or the tenant is on a plan only the owner changes (\`platform_tenant_plan_change_unavailable\`).`,
        429: `The tenant made its daily number of plan changes (\`platform_tenant_plan_change_limit\`).`,
      },
    });
  }
  /**
   * Read the plans an upgrade link's tenant may pick.
   * Needs no credential: the upgrade link's token names the tenant. A
   * tenant request-budget or plan AI-limit `429` carries the link in
   * `upgrade_url`.
   *
   * @returns PlatformTenantSelfPlanResponse The link's tenant, its plan and the plans it may pick.
   * @throws ApiError
   */
  public static getPlatformTenantUpgrade({
    token,
  }: {
    /**
     * The token from the tenant's plan page link.
     */
    token: string,
  }): CancelablePromise<PlatformTenantSelfPlanResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/platform-tenant-upgrade/plans',
      query: {
        'token': token,
      },
      errors: {
        404: `The link is invalid or expired.`,
        429: `Too many page requests from this address.`,
      },
    });
  }
  /**
   * Move an upgrade link's tenant to an offered plan.
   * Same rules as POST /v1/platform-tenant-self/plan-changes.
   * @returns PlatformTenantSelfPlanChange The change made for the link's tenant.
   * @throws ApiError
   */
  public static changePlatformTenantUpgrade({
    requestBody,
  }: {
    requestBody: PlatformTenantUpgradePageChangeRequest,
  }): CancelablePromise<PlatformTenantSelfPlanChange> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/platform-tenant-upgrade/plan-changes',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        404: `The link is invalid or expired; ask the provider for a new one.`,
        409: `The plan is not offered to the link's tenant, or only its provider changes its plan (\`platform_tenant_plan_change_unavailable\`).`,
        429: `Too many page requests, or the tenant's daily plan changes are used.`,
      },
    });
  }
  /**
   * List this tenant's finalized cross-app usage statements.
   * Requires a tenant-bound access token with platform_tenant:statements:read. Drafts and superseded revisions are never exposed. Statements overlapping the requested window are returned newest period and revision first.
   * @returns PlatformTenantSelfStatementListResponse One bounded page of finalized statements.
   * @throws ApiError
   */
  public static listPlatformTenantSelfStatements({
    periodStart,
    periodEnd,
    limit = 100,
    offset,
  }: {
    /**
     * Inclusive UTC-minute start of the lookup window; the range may be at most 90 days.
     */
    periodStart: string,
    /**
     * Exclusive UTC-minute end of the lookup window.
     */
    periodEnd: string,
    /**
     * Maximum statements in this page.
     */
    limit?: number,
    /**
     * Zero-based offset for the next page; use next_offset from the previous response.
     */
    offset?: number,
  }): CancelablePromise<PlatformTenantSelfStatementListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/platform-tenant-self/usage-statements',
      query: {
        'period_start': periodStart,
        'period_end': periodEnd,
        'limit': limit,
        'offset': offset,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
      },
    });
  }
  /**
   * Read one of this tenant's finalized statement revisions.
   * Draft, superseded, and other tenants' statements all appear as not found.
   * @returns PlatformTenantStatementResponse Finalized statement snapshot.
   * @throws ApiError
   */
  public static getPlatformTenantSelfStatement({
    statementId,
  }: {
    /**
     * Finalized immutable statement revision belonging to this token's tenant.
     */
    statementId: string,
  }): CancelablePromise<PlatformTenantStatementResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/platform-tenant-self/usage-statements/{statement_id}',
      path: {
        'statement_id': statementId,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
      },
    });
  }
}
