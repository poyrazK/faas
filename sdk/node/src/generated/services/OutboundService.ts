/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AIAgentTrialJob } from '../models/AIAgentTrialJob.js';
import type { AIAgentTrialRequest } from '../models/AIAgentTrialRequest.js';
import type { AIComparison } from '../models/AIComparison.js';
import type { AIComparisonRequest } from '../models/AIComparisonRequest.js';
import type { AIDeploymentUsageList } from '../models/AIDeploymentUsageList.js';
import type { AIDevelopmentIssue } from '../models/AIDevelopmentIssue.js';
import type { AIDevelopmentOverview } from '../models/AIDevelopmentOverview.js';
import type { AIDevelopmentSecret } from '../models/AIDevelopmentSecret.js';
import type { AIDevelopmentSuite } from '../models/AIDevelopmentSuite.js';
import type { AITaskAgentPins } from '../models/AITaskAgentPins.js';
import type { AITaskAssignment } from '../models/AITaskAssignment.js';
import type { AITaskConfig } from '../models/AITaskConfig.js';
import type { AITaskOutcome } from '../models/AITaskOutcome.js';
import type { AITaskPlan } from '../models/AITaskPlan.js';
import type { AITaskPlanRequest } from '../models/AITaskPlanRequest.js';
import type { AITaskReport } from '../models/AITaskReport.js';
import type { AITaskRollout } from '../models/AITaskRollout.js';
import type { AITaskRolloutConfig } from '../models/AITaskRolloutConfig.js';
import type { AITaskRolloutDecision } from '../models/AITaskRolloutDecision.js';
import type { AITaskRolloutLaunch } from '../models/AITaskRolloutLaunch.js';
import type { AITaskRolloutList } from '../models/AITaskRolloutList.js';
import type { AITaskRolloutReview } from '../models/AITaskRolloutReview.js';
import type { AITaskStudy } from '../models/AITaskStudy.js';
import type { AITaskStudyList } from '../models/AITaskStudyList.js';
import type { BuyGregaleAICreditRequest } from '../models/BuyGregaleAICreditRequest.js';
import type { CreatedOutboundAIAccessToken } from '../models/CreatedOutboundAIAccessToken.js';
import type { CreateOutboundAIAccessTokenRequest } from '../models/CreateOutboundAIAccessTokenRequest.js';
import type { CreateOutboundAIEvaluationRequest } from '../models/CreateOutboundAIEvaluationRequest.js';
import type { CreateOutboundAIPromptEvaluationRequest } from '../models/CreateOutboundAIPromptEvaluationRequest.js';
import type { CreateOutboundAIReplayRequest } from '../models/CreateOutboundAIReplayRequest.js';
import type { CreateOutboundAIRouteRequest } from '../models/CreateOutboundAIRouteRequest.js';
import type { CreateOutboundCredentialKeyRequest } from '../models/CreateOutboundCredentialKeyRequest.js';
import type { CreateOutboundIntegrationRequest } from '../models/CreateOutboundIntegrationRequest.js';
import type { GregaleAIConnection } from '../models/GregaleAIConnection.js';
import type { GregaleAICredit } from '../models/GregaleAICredit.js';
import type { GregaleAICreditCheckout } from '../models/GregaleAICreditCheckout.js';
import type { GregaleAIModelList } from '../models/GregaleAIModelList.js';
import type { OutboundAIAccessTokenList } from '../models/OutboundAIAccessTokenList.js';
import type { OutboundAIBudgetAlertList } from '../models/OutboundAIBudgetAlertList.js';
import type { OutboundAIContentPolicy } from '../models/OutboundAIContentPolicy.js';
import type { OutboundAICustomerLimit } from '../models/OutboundAICustomerLimit.js';
import type { OutboundAICustomerLimits } from '../models/OutboundAICustomerLimits.js';
import type { OutboundAICustomerUsageResponse } from '../models/OutboundAICustomerUsageResponse.js';
import type { OutboundAIEvaluation } from '../models/OutboundAIEvaluation.js';
import type { OutboundAIEvaluationList } from '../models/OutboundAIEvaluationList.js';
import type { OutboundAIPriceCatalogResponse } from '../models/OutboundAIPriceCatalogResponse.js';
import type { OutboundAIPriceListResponse } from '../models/OutboundAIPriceListResponse.js';
import type { OutboundAIPrompt } from '../models/OutboundAIPrompt.js';
import type { OutboundAIPromptCanary } from '../models/OutboundAIPromptCanary.js';
import type { OutboundAIPromptEvaluation } from '../models/OutboundAIPromptEvaluation.js';
import type { OutboundAIPromptEvaluationList } from '../models/OutboundAIPromptEvaluationList.js';
import type { OutboundAIPromptList } from '../models/OutboundAIPromptList.js';
import type { OutboundAIPromptStats } from '../models/OutboundAIPromptStats.js';
import type { OutboundAIPromptVersion } from '../models/OutboundAIPromptVersion.js';
import type { OutboundAIPromptVersionList } from '../models/OutboundAIPromptVersionList.js';
import type { OutboundAIQualityAlertList } from '../models/OutboundAIQualityAlertList.js';
import type { OutboundAIReplay } from '../models/OutboundAIReplay.js';
import type { OutboundAIRequestContent } from '../models/OutboundAIRequestContent.js';
import type { OutboundAIRequestLogList } from '../models/OutboundAIRequestLogList.js';
import type { OutboundAIRoute } from '../models/OutboundAIRoute.js';
import type { OutboundAIRouteCanary } from '../models/OutboundAIRouteCanary.js';
import type { OutboundAIRouteCanaryStatus } from '../models/OutboundAIRouteCanaryStatus.js';
import type { OutboundAIRouteList } from '../models/OutboundAIRouteList.js';
import type { OutboundAIRouteStats } from '../models/OutboundAIRouteStats.js';
import type { OutboundAITagLimits } from '../models/OutboundAITagLimits.js';
import type { OutboundAITagUsageExportRow } from '../models/OutboundAITagUsageExportRow.js';
import type { OutboundAITagUsageResponse } from '../models/OutboundAITagUsageResponse.js';
import type { OutboundAITraceList } from '../models/OutboundAITraceList.js';
import type { OutboundAITraceResponse } from '../models/OutboundAITraceResponse.js';
import type { OutboundAIUsageResponse } from '../models/OutboundAIUsageResponse.js';
import type { OutboundAIUserUsageResponse } from '../models/OutboundAIUserUsageResponse.js';
import type { OutboundAppBinding } from '../models/OutboundAppBinding.js';
import type { OutboundAppBindingList } from '../models/OutboundAppBindingList.js';
import type { OutboundBindingProbePolicy } from '../models/OutboundBindingProbePolicy.js';
import type { OutboundBindingUsageResponse } from '../models/OutboundBindingUsageResponse.js';
import type { OutboundCredentialKey } from '../models/OutboundCredentialKey.js';
import type { OutboundCredentialKeyList } from '../models/OutboundCredentialKeyList.js';
import type { OutboundIntegrationOffer } from '../models/OutboundIntegrationOffer.js';
import type { OutboundIntegrationOfferList } from '../models/OutboundIntegrationOfferList.js';
import type { OutboundIntegrationUsageResponse } from '../models/OutboundIntegrationUsageResponse.js';
import type { Problem } from '../models/Problem.js';
import type { PushOutboundAIPromptVersionRequest } from '../models/PushOutboundAIPromptVersionRequest.js';
import type { PushOutboundAIPromptVersionResponse } from '../models/PushOutboundAIPromptVersionResponse.js';
import type { PutOutboundAICustomerLimitRequest } from '../models/PutOutboundAICustomerLimitRequest.js';
import type { PutOutboundAIFeedbackRequest } from '../models/PutOutboundAIFeedbackRequest.js';
import type { PutOutboundAIPolicyRequest } from '../models/PutOutboundAIPolicyRequest.js';
import type { PutOutboundAIPricesRequest } from '../models/PutOutboundAIPricesRequest.js';
import type { PutOutboundAIPromptCanaryRequest } from '../models/PutOutboundAIPromptCanaryRequest.js';
import type { PutOutboundAIPromptLiveRequest } from '../models/PutOutboundAIPromptLiveRequest.js';
import type { PutOutboundAIRouteCanaryRequest } from '../models/PutOutboundAIRouteCanaryRequest.js';
import type { PutOutboundAIRouteTargetsRequest } from '../models/PutOutboundAIRouteTargetsRequest.js';
import type { PutOutboundAITagLimitsRequest } from '../models/PutOutboundAITagLimitsRequest.js';
import type { PutOutboundBindingAIBudgetRequest } from '../models/PutOutboundBindingAIBudgetRequest.js';
import type { PutOutboundBindingAIGuardrailsRequest } from '../models/PutOutboundBindingAIGuardrailsRequest.js';
import type { PutOutboundBindingDailyRequestBudgetRequest } from '../models/PutOutboundBindingDailyRequestBudgetRequest.js';
import type { PutOutboundCredentialRequest } from '../models/PutOutboundCredentialRequest.js';
import type { PutOutboundDailyRequestBudgetRequest } from '../models/PutOutboundDailyRequestBudgetRequest.js';
import type { PutOutboundRequestPolicyRequest } from '../models/PutOutboundRequestPolicyRequest.js';
import type { PutOutboundRunsBindingRequest } from '../models/PutOutboundRunsBindingRequest.js';
import type { UpdateOutboundBindingPolicyRequest } from '../models/UpdateOutboundBindingPolicyRequest.js';
import type { CancelablePromise } from '../core/CancelablePromise.js';
import { OpenAPI } from '../core/OpenAPI.js';
import { request as __request } from '../core/request.js';
export class OutboundService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * Read an explicitly configured outbound probe policy
   * Read a customer-owned integration's safe-method probe configuration. This does not send traffic to a provider.
   * @returns OutboundBindingProbePolicy Probe policy
   * @returns Problem Probe policy lookup was rejected or the catalog is unavailable
   * @throws ApiError
   */
  public static getOutboundBindingProbePolicy({
    integration,
  }: {
    /**
     * Customer-owned outbound integration identifier.
     */
    integration: string,
  }): CancelablePromise<OutboundBindingProbePolicy | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/integrations/{integration}/probe-policy',
      path: {
        'integration': integration,
      },
    });
  }
  /**
   * Configure an outbound binding probe
   * Declare a GET or HEAD path safe to probe and its expected 2xx status. The path must fit the customer-owned integration's route policy. Configuration sends no provider requests. Requires deploy-write access and MFA.
   * @returns OutboundBindingProbePolicy Confirmed probe policy
   * @returns Problem Probe policy update was rejected or could not be persisted
   * @throws ApiError
   */
  public static setOutboundBindingProbePolicy({
    integration,
    requestBody,
  }: {
    /**
     * Customer-owned outbound integration identifier.
     */
    integration: string,
    requestBody: OutboundBindingProbePolicy,
  }): CancelablePromise<OutboundBindingProbePolicy | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/outbound/integrations/{integration}/probe-policy',
      path: {
        'integration': integration,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Remove an outbound binding probe configuration
   * Remove a customer-owned integration's probe policy, invalidating prior evidence. Requires deploy-write access and MFA. This does not revoke provider credentials.
   * @returns Problem Probe policy removal was rejected or could not be persisted
   * @throws ApiError
   */
  public static deleteOutboundBindingProbePolicy({
    integration,
  }: {
    /**
     * Customer-owned outbound integration identifier.
     */
    integration: string,
  }): CancelablePromise<Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/outbound/integrations/{integration}/probe-policy',
      path: {
        'integration': integration,
      },
    });
  }
  /**
   * List managed outbound integrations available to this account.
   * Provider credentials and gateway tokens are never returned.
   * @returns OutboundIntegrationOfferList Available managed integrations.
   * @throws ApiError
   */
  public static listOutboundIntegrationOffers(): CancelablePromise<OutboundIntegrationOfferList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/integrations',
      errors: {
        401: `code: unauthorized`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Create a customer-owned managed outbound integration.
   * Requires MFA and deploy-write scope. The origin must resolve only to globally reachable addresses. Provider Authorization is uploaded separately and sealed at rest.
   * @returns OutboundIntegrationOffer Customer integration created without credential material.
   * @throws ApiError
   */
  public static createOutboundIntegration({
    requestBody,
  }: {
    requestBody: CreateOutboundIntegrationRequest,
  }): CancelablePromise<OutboundIntegrationOffer> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/outbound/integrations',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        409: `The account already has an integration with this name.`,
        429: `The account has reached its customer integration limit.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Set or rotate a customer-held outbound provider credential.
   * The Authorization value is sealed at rest and never returned. Requires MFA and deploy-write scope.
   * @returns void
   * @throws ApiError
   */
  public static putOutboundCredential({
    integration,
    requestBody,
  }: {
    /**
     * UUID of an account-owned customer-sealed integration.
     */
    integration: string,
    requestBody: PutOutboundCredentialRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/outbound/integrations/{integration}/credential',
      path: {
        'integration': integration,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Revoke a customer-held outbound provider credential.
   * Idempotent for an existing integration; subsequent gateway calls fail closed.
   * @returns void
   * @throws ApiError
   */
  public static deleteOutboundCredential({
    integration,
  }: {
    /**
     * UUID of an account-owned customer-sealed integration.
     */
    integration: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/outbound/integrations/{integration}/credential',
      path: {
        'integration': integration,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Set or clear a customer-owned integration's daily request limit.
   * Requires MFA and deploy-write scope. The configured value cannot exceed the account plan's per-integration ceiling. Set daily_request_limit to null to clear the customer-selected limit.
   * @returns void
   * @throws ApiError
   */
  public static setOutboundIntegrationDailyBudget({
    integration,
    requestBody,
  }: {
    /**
     * UUID of the integration whose daily budget is being changed.
     */
    integration: string,
    requestBody: PutOutboundDailyRequestBudgetRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/outbound/integrations/{integration}/budget',
      path: {
        'integration': integration,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Replace a customer-owned integration's rate, burst, concurrency, and timeout policy.
   * Requires MFA and deploy-write scope. Every value must fit the account plan ceiling. Changes are enforced on subsequent admissions without an outbound gateway restart; already-admitted calls keep their existing deadline.
   * @returns void
   * @throws ApiError
   */
  public static setOutboundIntegrationRequestPolicy({
    integration,
    requestBody,
  }: {
    /**
     * UUID of the customer-owned integration whose request policy is being changed.
     */
    integration: string,
    requestBody: PutOutboundRequestPolicyRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/outbound/integrations/{integration}/request-policy',
      path: {
        'integration': integration,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Set or clear a customer-owned integration's AI provider and daily token limit.
   * Requires MFA and deploy-write scope. The gateway extracts token usage from responses in the selected provider's format and stops new calls once the UTC day's settled input plus output tokens reach the limit; calls already in flight may finish above it.
   * @returns void
   * @throws ApiError
   */
  public static setOutboundIntegrationAiPolicy({
    integration,
    requestBody,
  }: {
    /**
     * UUID of the customer-owned integration whose AI gateway settings are being changed.
     */
    integration: string,
    requestBody: PutOutboundAIPolicyRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/outbound/integrations/{integration}/ai',
      path: {
        'integration': integration,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read one UTC day of AI gateway token usage by caller and model.
   * Requires MFA and read scope. Rollups are kept for 90 days.
   * @returns OutboundAIUsageResponse AI usage for the selected day.
   * @throws ApiError
   */
  public static getOutboundIntegrationAiUsage({
    integration,
    date,
  }: {
    /**
     * UUID of the integration whose AI usage is being read.
     */
    integration: string,
    /**
     * UTC day as YYYY-MM-DD within the last 90 days; defaults to today.
     */
    date?: string,
  }): CancelablePromise<OutboundAIUsageResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/integrations/{integration}/ai-usage',
      path: {
        'integration': integration,
      },
      query: {
        'date': date,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read one UTC day of AI gateway usage by end user.
   * Requires MFA and read scope. End users are the X-Gregale-AI-User values apps send; rows are kept for 31 days and listed by cost, then tokens.
   * @returns OutboundAIUserUsageResponse Per-end-user AI usage for the selected day.
   * @throws ApiError
   */
  public static getOutboundIntegrationAiUserUsage({
    integration,
    date,
    endUser,
    limit,
  }: {
    /**
     * UUID of the integration whose per-end-user AI usage is being read.
     */
    integration: string,
    /**
     * UTC day as YYYY-MM-DD within the last 31 days; defaults to today.
     */
    date?: string,
    /**
     * Read only this end user's row ("~other" reads the overflow row).
     */
    endUser?: string,
    /**
     * Rows to return, 1 to 1000; defaults to 1000.
     */
    limit?: number,
  }): CancelablePromise<OutboundAIUserUsageResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/integrations/{integration}/ai-usage/users',
      path: {
        'integration': integration,
      },
      query: {
        'date': date,
        'end_user': endUser,
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read one UTC day of AI gateway usage by customer.
   * Requires MFA and read scope. Customers are the platform tenants apps name with the X-Gregale-AI-Customer header; rows are kept for 90 days and listed by cost, then tokens.
   * @returns OutboundAICustomerUsageResponse Per-customer AI usage for the selected day.
   * @throws ApiError
   */
  public static getOutboundIntegrationAiCustomerUsage({
    integration,
    date,
    customer,
    limit,
  }: {
    /**
     * UUID of the integration whose per-customer AI usage is being read.
     */
    integration: string,
    /**
     * UTC day of the customer rows as YYYY-MM-DD, at most 90 days ago; defaults to today.
     */
    date?: string,
    /**
     * Read only this customer, named by platform tenant UUID or ref:EXTERNAL_REF.
     */
    customer?: string,
    /**
     * Customer rows to return, 1 to 1000; defaults to 1000.
     */
    limit?: number,
  }): CancelablePromise<OutboundAICustomerUsageResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/integrations/{integration}/ai-usage/customers',
      path: {
        'integration': integration,
      },
      query: {
        'date': date,
        'customer': customer,
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Export per-end-user AI gateway usage for a range of UTC days.
   * Requires MFA and read scope. Streams every per-end-user row of the days from through to, ordered by day and end user. CSV columns are usage_date, end_user, requests, error_requests, input_tokens, output_tokens, tokens and cost_millicents; NDJSON lines carry the same fields.
   * @returns binary Per-end-user usage rows.
   * @throws ApiError
   */
  public static exportOutboundIntegrationAiUserUsage({
    integration,
    from,
    to,
    format = 'ndjson',
  }: {
    /**
     * UUID of the integration whose per-end-user AI usage is exported.
     */
    integration: string,
    /**
     * First UTC day as YYYY-MM-DD within the last 31 days; defaults to today.
     */
    from?: string,
    /**
     * Last UTC day as YYYY-MM-DD, not before from; defaults to today.
     */
    to?: string,
    /**
     * NDJSON lines (the default) or CSV rows with a header.
     */
    format?: 'ndjson' | 'csv',
  }): CancelablePromise<Blob> {
    return __request(this?.clientConfig ?? OpenAPI, {
      responseType: 'blob',
      method: 'GET',
      url: '/v1/outbound/integrations/{integration}/ai-usage/users/export',
      path: {
        'integration': integration,
      },
      query: {
        'from': from,
        'to': to,
        'format': format,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List the AI models Gregale supplies.
   * Requires MFA and read scope. These models need no provider key; calls are paid from the plan allowance and prepaid credit.
   * @returns GregaleAIModelList Models and prices.
   * @throws ApiError
   */
  public static listGregaleAiModels(): CancelablePromise<GregaleAIModelList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/gregale-models',
      errors: {
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Get the integration for Gregale-supplied models, creating it on first use.
   * Requires MFA and deploy-write scope. Bind the returned integration to an app to let it call the models.
   * @returns GregaleAIConnection The account integration.
   * @throws ApiError
   */
  public static connectGregaleAiModels(): CancelablePromise<GregaleAIConnection> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/outbound/gregale-models/connection',
      errors: {
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read the AI allowance and credit.
   * Requires MFA and read scope. Lists the credit packs on sale and the newest credit changes.
   * @returns GregaleAICredit Allowance, credit, packs and changes.
   * @throws ApiError
   */
  public static getGregaleAiCredit(): CancelablePromise<GregaleAICredit> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/gregale-models/credit',
      errors: {
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Start a checkout for one AI credit pack.
   * Requires MFA with a recent step-up, admin scope and a verified email. Credit is added when the payment completes.
   * @returns GregaleAICreditCheckout Where to pay.
   * @throws ApiError
   */
  public static buyGregaleAiCredit({
    requestBody,
  }: {
    requestBody: BuyGregaleAICreditRequest,
  }): CancelablePromise<GregaleAICreditCheckout> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/outbound/gregale-models/credit/checkouts',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read the built-in AI price catalog of one provider.
   * Requires MFA and read scope. The catalog prices the models an integration's own price list does not name. Prices are the providers' list prices in US dollars, rounded up.
   * @returns OutboundAIPriceCatalogResponse The provider's catalog, or the one entry that prices the model.
   * @throws ApiError
   */
  public static getOutboundAiPriceCatalog({
    provider,
    model,
  }: {
    /**
     * AI provider whose catalog is listed.
     */
    provider: 'openai' | 'anthropic' | 'gemini' | 'azure_openai' | 'bedrock' | 'vertex',
    /**
     * Return only the catalog entry that would price this model.
     */
    model?: string,
  }): CancelablePromise<OutboundAIPriceCatalogResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/ai-price-catalog',
      query: {
        'provider': provider,
        'model': model,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
      },
    });
  }
  /**
   * Read the AI price list in effect.
   * Requires MFA and read scope. Returns the prices the integration's calls are costed at.
   * @returns OutboundAIPriceListResponse The price list in effect.
   * @throws ApiError
   */
  public static getOutboundIntegrationAiPrices({
    integration,
  }: {
    /**
     * UUID of the AI integration whose price list is read or replaced.
     */
    integration: string,
  }): CancelablePromise<OutboundAIPriceListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/integrations/{integration}/ai-prices',
      path: {
        'integration': integration,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Replace a customer AI integration's price list.
   * Requires MFA and deploy-write scope. The new list prices calls settled from now on; earlier lists stay for costs already recorded.
   * @returns void
   * @throws ApiError
   */
  public static setOutboundIntegrationAiPrices({
    integration,
    requestBody,
  }: {
    /**
     * UUID of the AI integration whose price list is read or replaced.
     */
    integration: string,
    requestBody: PutOutboundAIPricesRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/outbound/integrations/{integration}/ai-prices',
      path: {
        'integration': integration,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List an integration's extra provider keys.
   * Requires MFA and read scope. Values are write-only and never returned.
   * @returns OutboundCredentialKeyList Extra keys, oldest first.
   * @throws ApiError
   */
  public static listOutboundCredentialKeys({
    integration,
  }: {
    /**
     * UUID of the integration whose extra provider keys are listed or added.
     */
    integration: string,
  }): CancelablePromise<OutboundCredentialKeyList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/integrations/{integration}/credential-keys',
      path: {
        'integration': integration,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Add an extra provider key to a customer-sealed integration.
   * Requires MFA and deploy-write scope. The outbound gateway picks keys round-robin and moves a call to the next key when one returns 429. At most 8 extra keys.
   * @returns OutboundCredentialKey Key sealed and stored.
   * @throws ApiError
   */
  public static createOutboundCredentialKey({
    integration,
    requestBody,
  }: {
    /**
     * UUID of the integration whose extra provider keys are listed or added.
     */
    integration: string,
    requestBody: CreateOutboundCredentialKeyRequest,
  }): CancelablePromise<OutboundCredentialKey> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/outbound/integrations/{integration}/credential-keys',
      path: {
        'integration': integration,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        409: `A key with this label already exists.`,
        429: `The integration has reached its extra key limit.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Remove an extra provider key.
   * Requires MFA and deploy-write scope. The outbound gateway stops using it on its next call.
   * @returns void
   * @throws ApiError
   */
  public static deleteOutboundCredentialKey({
    integration,
    key,
  }: {
    /**
     * UUID of the integration that holds the extra key.
     */
    integration: string,
    /**
     * UUID of the extra key.
     */
    key: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/outbound/integrations/{integration}/credential-keys/{key}',
      path: {
        'integration': integration,
        'key': key,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read one UTC day of AI gateway usage by tag.
   * Requires MFA and read scope. Tags are the key=value pairs apps send in X-Gregale-AI-Tags; rows are kept for 31 days and listed by cost, then tokens, with each tag's daily cost limit.
   * @returns OutboundAITagUsageResponse AI usage by tag for the selected day.
   * @throws ApiError
   */
  public static getOutboundAiTagUsage({
    integration,
    date,
    key,
    limit,
  }: {
    /**
     * UUID of the integration whose AI usage by tag is being read.
     */
    integration: string,
    /**
     * UTC day of the tag rows as YYYY-MM-DD within the last 31 days; defaults to today.
     */
    date?: string,
    /**
     * Read only this tag key's tags, its overflow row included.
     */
    key?: string,
    /**
     * Tag rows to return, 1 to 1000; defaults to 1000.
     */
    limit?: number,
  }): CancelablePromise<OutboundAITagUsageResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/integrations/{integration}/ai-usage/tags',
      path: {
        'integration': integration,
      },
      query: {
        'date': date,
        'key': key,
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Export a day range of AI gateway usage by tag.
   * Requires MFA and read scope. Streams every tag row of the UTC days from through to, optionally of one key, ordered by day and tag, as NDJSON (the default) or CSV with the columns of OutboundAITagUsageExportRow.
   * @returns OutboundAITagUsageExportRow The tag rows of the range.
   * @throws ApiError
   */
  public static exportOutboundAiTagUsage({
    integration,
    from,
    to,
    key,
    format,
  }: {
    /**
     * UUID of the integration whose AI usage by tag is exported.
     */
    integration: string,
    /**
     * First UTC day of the export as YYYY-MM-DD within the last 31 days; defaults to today.
     */
    from?: string,
    /**
     * Last UTC day of the export as YYYY-MM-DD, not before from; defaults to today.
     */
    to?: string,
    /**
     * Export only this tag key's rows, its overflow row included.
     */
    key?: string,
    /**
     * ndjson (the default) or csv.
     */
    format?: 'ndjson' | 'csv',
  }): CancelablePromise<OutboundAITagUsageExportRow> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/integrations/{integration}/ai-usage/tags/export',
      path: {
        'integration': integration,
      },
      query: {
        'from': from,
        'to': to,
        'key': key,
        'format': format,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List an AI integration's per-customer daily limits.
   * Requires MFA and read scope. Returns the customers with limits of their own, at most 1000, and the integration's per-customer defaults they replace.
   * @returns OutboundAICustomerLimits The integration's per-customer limits.
   * @throws ApiError
   */
  public static listOutboundAiCustomerLimits({
    integration,
  }: {
    /**
     * UUID of the managed AI integration whose customer limits are read.
     */
    integration: string,
  }): CancelablePromise<OutboundAICustomerLimits> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/integrations/{integration}/ai-customer-limits',
      path: {
        'integration': integration,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Set one customer's own daily AI limits.
   * Requires MFA and deploy-write scope and AI handling on the integration. A call that names the customer with X-Gregale-AI-Customer is refused with 429 outbound_ai_customer_limit, carrying limit, observed and docs_url, once the customer's settled UTC-day use reaches a limit, before the provider. An integration gives at most 1000 customers limits of their own; one more answers 409 outbound_ai_customer_limits_full.
   * @returns OutboundAICustomerLimit The customer's limits as stored.
   * @throws ApiError
   */
  public static setOutboundAiCustomerLimit({
    integration,
    customer,
    requestBody,
  }: {
    /**
     * UUID of the managed AI integration whose customer limit changes.
     */
    integration: string,
    /**
     * The customer, by platform tenant UUID or ref:EXTERNAL_REF.
     */
    customer: string,
    requestBody: PutOutboundAICustomerLimitRequest,
  }): CancelablePromise<OutboundAICustomerLimit> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/outbound/integrations/{integration}/ai-customer-limits/{customer}',
      path: {
        'integration': integration,
        'customer': customer,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        409: `The integration already gives 1000 customers limits of their own.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Remove one customer's own daily AI limits.
   * Requires MFA and deploy-write scope. The integration's per-customer limits apply to the customer again.
   * @returns void
   * @throws ApiError
   */
  public static deleteOutboundAiCustomerLimit({
    integration,
    customer,
  }: {
    /**
     * UUID of the managed AI integration whose customer limit changes.
     */
    integration: string,
    /**
     * The customer, by platform tenant UUID or ref:EXTERNAL_REF.
     */
    customer: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/outbound/integrations/{integration}/ai-customer-limits/{customer}',
      path: {
        'integration': integration,
        'customer': customer,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read an AI integration's per-tag daily cost limits.
   * Requires MFA and read scope. Returns each tag's daily cost limit.
   * @returns OutboundAITagLimits The integration's tag limits, ordered by tag.
   * @throws ApiError
   */
  public static getOutboundAiTagLimits({
    integration,
  }: {
    /**
     * UUID of the managed AI integration.
     */
    integration: string,
  }): CancelablePromise<OutboundAITagLimits> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/integrations/{integration}/ai-tag-limits',
      path: {
        'integration': integration,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Replace an AI integration's per-tag daily cost limits.
   * Requires MFA and deploy-write scope. A call carrying a limited tag is refused with 429 outbound_budget_exhausted (X-Gregale-Outbound-Rejection tag_daily_cost_limit) when the tag's settled UTC-day cost, live reservations and the call's reservation would pass the limit. An empty list removes every limit.
   * @returns void
   * @throws ApiError
   */
  public static setOutboundAiTagLimits({
    integration,
    requestBody,
  }: {
    /**
     * UUID of the managed AI integration.
     */
    integration: string,
    requestBody: PutOutboundAITagLimitsRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/outbound/integrations/{integration}/ai-tag-limits',
      path: {
        'integration': integration,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List AI budget alerts recorded at 80% and 100%.
   * Requires MFA and read scope. Newest first; kept for 90 days.
   * @returns OutboundAIBudgetAlertList Budget alerts.
   * @throws ApiError
   */
  public static listOutboundAiBudgetAlerts({
    integration,
    limit,
  }: {
    /**
     * UUID of the integration whose AI budget alerts are listed.
     */
    integration: string,
    /**
     * Page size, 1 to 100 (default 100).
     */
    limit?: number,
  }): CancelablePromise<OutboundAIBudgetAlertList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/integrations/{integration}/ai-alerts',
      path: {
        'integration': integration,
      },
      query: {
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Page the opt-in AI request log.
   * Requires MFA and read scope. Newest first; rows are kept for 7 days and hold metadata. content_captured marks calls whose bodies were captured.
   * @returns OutboundAIRequestLogList One page of logged calls.
   * @throws ApiError
   */
  public static listOutboundAiRequestLog({
    integration,
    limit,
    before,
  }: {
    /**
     * UUID of the integration whose AI request log is read.
     */
    integration: string,
    /**
     * Page size, 1 to 200 (default 200).
     */
    limit?: number,
    /**
     * The previous page's next_before.
     */
    before?: string,
  }): CancelablePromise<OutboundAIRequestLogList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/integrations/{integration}/ai-requests',
      path: {
        'integration': integration,
      },
      query: {
        'limit': limit,
        'before': before,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Page an integration's AI traces.
   * Requires MFA and read scope. A trace groups the calls of one agent task, named by X-Gregale-AI-Trace or the trace ID of a W3C traceparent header. Traces are recorded while the integration keeps a request log or has trace limits, and are kept for 7 days. Newest last call first.
   * @returns OutboundAITraceList One page of traces.
   * @throws ApiError
   */
  public static listOutboundAiTraces({
    integration,
    limit,
    before,
    appId,
    endUser,
  }: {
    /**
     * UUID of the integration whose AI traces are read.
     */
    integration: string,
    /**
     * Traces per page, 1 to 200 (default 200).
     */
    limit?: number,
    /**
     * The previous page's next_before, to read traces last called earlier.
     */
    before?: string,
    /**
     * Only traces whose first call came from this app.
     */
    appId?: string,
    /**
     * Only traces whose first call named this X-Gregale-AI-User.
     */
    endUser?: string,
  }): CancelablePromise<OutboundAITraceList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/integrations/{integration}/ai-traces',
      path: {
        'integration': integration,
      },
      query: {
        'limit': limit,
        'before': before,
        'app_id': appId,
        'end_user': endUser,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read an AI trace with its logged calls.
   * Requires MFA and read scope. Calls are the trace's request-log entries, oldest first, at most 500; calls_truncated marks a longer trace.
   * @returns OutboundAITraceResponse The trace.
   * @throws ApiError
   */
  public static getOutboundAiTrace({
    integration,
    trace,
  }: {
    /**
     * UUID of the integration that recorded the trace.
     */
    integration: string,
    /**
     * The trace ID, path-escaped.
     */
    trace: string,
  }): CancelablePromise<OutboundAITraceResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/integrations/{integration}/ai-traces/{trace}',
      path: {
        'integration': integration,
        'trace': trace,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List an integration's AI quality drift alerts.
   * Requires MFA and read scope. Alerts are newest first and kept for 31 days; each fires once per model, metric and UTC day.
   * @returns OutboundAIQualityAlertList The alerts.
   * @throws ApiError
   */
  public static listOutboundAiQualityAlerts({
    integration,
    limit,
  }: {
    /**
     * UUID of the integration whose alerts are listed.
     */
    integration: string,
    /**
     * Alerts to return, 1 to 100 (default 50).
     */
    limit?: number,
  }): CancelablePromise<OutboundAIQualityAlertList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/integrations/{integration}/ai-quality-alerts',
      path: {
        'integration': integration,
      },
      query: {
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Rate a logged AI call.
   * Requires MFA and deploy-write scope. Apps rate their own calls through the gateway at /i/{integration}/_gregale/feedback; this rates any logged call on a person's behalf. A later rating replaces the earlier one, and the call's daily usage counts the change.
   * @returns void
   * @throws ApiError
   */
  public static putOutboundAiRequestFeedback({
    integration,
    request,
    requestBody,
  }: {
    /**
     * UUID of the integration that logged the call.
     */
    integration: string,
    /**
     * ID of the request-log entry, the value X-Gregale-AI-Call returned.
     */
    request: string,
    requestBody: PutOutboundAIFeedbackRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/outbound/integrations/{integration}/ai-requests/{request}/feedback',
      path: {
        'integration': integration,
        'request': request,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Replay a captured AI call on other integrations or models.
   * Requires MFA and deploy-write scope. The outbound gateway resends the captured request to each target without streaming; the calls count against the targets' budgets. At most 100 replays per integration per UTC day.
   * @returns OutboundAIReplay The pending replay.
   * @throws ApiError
   */
  public static createOutboundAiReplay({
    integration,
    request,
    requestBody,
  }: {
    /**
     * UUID of the integration whose captured call is replayed.
     */
    integration: string,
    /**
     * ID of the request-log entry whose capture is replayed.
     */
    request: string,
    requestBody: CreateOutboundAIReplayRequest,
  }): CancelablePromise<OutboundAIReplay> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/outbound/integrations/{integration}/ai-requests/{request}/replays',
      path: {
        'integration': integration,
        'request': request,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        409: `The call has no capture that can be resent.`,
        429: `The integration reached its replays for the UTC day.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read an AI replay and its results.
   * Requires MFA and read scope. Replays are kept for 3 days.
   * @returns OutboundAIReplay The replay.
   * @throws ApiError
   */
  public static getOutboundAiReplay({
    replay,
  }: {
    /**
     * UUID of the replay.
     */
    replay: string,
  }): CancelablePromise<OutboundAIReplay> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/ai-replays/{replay}',
      path: {
        'replay': replay,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Replace an AI integration's content guardrails.
   * Requires MFA and deploy-write scope. An active policy requires an AI provider; with one, request bodies the gateway cannot read are refused.
   * @returns void
   * @throws ApiError
   */
  public static putOutboundAiContentPolicy({
    integration,
    requestBody,
  }: {
    /**
     * UUID of the customer AI integration.
     */
    integration: string,
    requestBody: OutboundAIContentPolicy,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/outbound/integrations/{integration}/ai-content-policy',
      path: {
        'integration': integration,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read one logged AI call's captured bodies.
   * Requires MFA and read scope. Returns the start of the request and response bodies the gateway sent and received when request_log_content was on. Captures are kept for 3 days; a call without one is not found.
   * @returns OutboundAIRequestContent The captured bodies.
   * @throws ApiError
   */
  public static getOutboundAiRequestContent({
    integration,
    request,
  }: {
    /**
     * UUID of the integration whose logged call is rated.
     */
    integration: string,
    /**
     * ID of the request-log entry.
     */
    request: string,
  }): CancelablePromise<OutboundAIRequestContent> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/integrations/{integration}/ai-requests/{request}/content',
      path: {
        'integration': integration,
        'request': request,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List the account's AI fallback routes.
   * Requires MFA and read scope. Lists every AI route the account owns.
   * @returns OutboundAIRouteList AI routes.
   * @throws ApiError
   */
  public static listOutboundAiRoutes(): CancelablePromise<OutboundAIRouteList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/ai-routes',
      errors: {
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Create an AI fallback route over managed AI integrations.
   * Requires MFA and deploy-write scope. Every target must be an enabled managed AI integration of this account; a native route needs one ai_provider, an openai route translates OpenAI chat completions for anthropic and gemini targets. Apps call $GREGALE_OUTBOUND_URL/r/{id}/{provider path}; the gateway tries targets in order and moves on after a budget or availability rejection, a provider 408, 429 or 5xx, or a transport error, before any response byte is sent.
   * @returns OutboundAIRoute Route created.
   * @throws ApiError
   */
  public static createOutboundAiRoute({
    requestBody,
  }: {
    requestBody: CreateOutboundAIRouteRequest,
  }): CancelablePromise<OutboundAIRoute> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/outbound/ai-routes',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        409: `A route with this name already exists.`,
        429: `The account has reached its AI route limit.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read one AI fallback route.
   * Requires MFA and read scope.
   * @returns OutboundAIRoute The route.
   * @throws ApiError
   */
  public static getOutboundAiRoute({
    route,
  }: {
    /**
     * UUID of the AI route.
     */
    route: string,
  }): CancelablePromise<OutboundAIRoute> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/ai-routes/{route}',
      path: {
        'route': route,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Delete an AI fallback route.
   * Requires MFA and deploy-write scope.
   * @returns void
   * @throws ApiError
   */
  public static deleteOutboundAiRoute({
    route,
  }: {
    /**
     * UUID of the AI route.
     */
    route: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/outbound/ai-routes/{route}',
      path: {
        'route': route,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Replace an AI route's ordered targets.
   * Requires MFA and deploy-write scope. The same ownership and route-format rules as creation apply.
   * @returns void
   * @throws ApiError
   */
  public static setOutboundAiRouteTargets({
    route,
    requestBody,
  }: {
    /**
     * UUID of the AI route whose targets are replaced.
     */
    route: string,
    requestBody: PutOutboundAIRouteTargetsRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/outbound/ai-routes/{route}/targets',
      path: {
        'route': route,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read an AI route's model canary with both targets' counts.
   * Requires MFA and read scope. Returns the canary with the route's first target's and the canary target's settled attempts over the canary's window. A route without a canary is not found.
   * @returns OutboundAIRouteCanaryStatus The canary and its counts.
   * @throws ApiError
   */
  public static getOutboundAiRouteCanary({
    route,
  }: {
    /**
     * UUID of the AI route whose model canary is read or changed.
     */
    route: string,
  }): CancelablePromise<OutboundAIRouteCanaryStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/ai-routes/{route}/canary',
      path: {
        'route': route,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Start or replace an AI route's model canary.
   * Requires MFA and deploy-write scope. The canary target receives the given share of the route's calls first and is rolled back by the outbound gateway when its error rate or time to first byte is worse than the first target's by more than the margins. Replacing a canary clears its counts.
   * @returns OutboundAIRouteCanary The canary, active.
   * @throws ApiError
   */
  public static setOutboundAiRouteCanary({
    route,
    requestBody,
  }: {
    /**
     * UUID of the AI route whose model canary is read or changed.
     */
    route: string,
    requestBody: PutOutboundAIRouteCanaryRequest,
  }): CancelablePromise<OutboundAIRouteCanary> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/outbound/ai-routes/{route}/canary',
      path: {
        'route': route,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Stop an AI route's model canary.
   * Requires MFA and deploy-write scope. The route keeps its targets in order.
   * @returns void
   * @throws ApiError
   */
  public static deleteOutboundAiRouteCanary({
    route,
  }: {
    /**
     * UUID of the AI route whose model canary is read or changed.
     */
    route: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/outbound/ai-routes/{route}/canary',
      path: {
        'route': route,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read an AI route's targets' recent attempts.
   * Requires MFA and read scope. Returns each target's settled attempts, errors, mean time to first byte and mean cost per successful attempt over the window latency and cost routes judge. Attempts are counted for latency and cost routes and during a canary; other routes report zeros.
   * @returns OutboundAIRouteStats The route's targets' attempts.
   * @throws ApiError
   */
  public static getOutboundAiRouteStats({
    route,
  }: {
    /**
     * UUID of the AI route whose targets' recent attempts are read.
     */
    route: string,
  }): CancelablePromise<OutboundAIRouteStats> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/ai-routes/{route}/stats',
      path: {
        'route': route,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Promote an AI route's model canary.
   * Requires MFA and deploy-write scope. Moves the canary target to the front of the route, keeps the other targets in order, and ends the canary.
   * @returns OutboundAIRoute The route with its new order.
   * @throws ApiError
   */
  public static promoteOutboundAiRouteCanary({
    route,
  }: {
    /**
     * UUID of the AI route whose canary target becomes its first target.
     */
    route: string,
  }): CancelablePromise<OutboundAIRoute> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/outbound/ai-routes/{route}/canary/promote',
      path: {
        'route': route,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        409: `code: conflict`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Inspect a comparison or approve a quoted test run.
   * Requires MFA, deploy write and AI content read. Without a quote no inference occurs. Prices use USD millicents.
   * @returns AIComparison Eligible examples or a cost estimate.
   * @throws ApiError
   */
  public static compareOutboundAiModels({
    route,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * AI route ID.
     */
    route: string,
    requestBody: AIComparisonRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<AIComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/outbound/ai-routes/{route}/comparisons',
      path: {
        'route': route,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        409: `Quote is stale.`,
        429: `Evaluation quota exhausted.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Estimate a comparison without running it.
   * Returns the eligible examples, or the estimate and the quote that approves this exact comparison. Calls no provider and starts nothing. Requires MFA, deploy write and AI content read. Prices use USD millicents.
   * @returns AIComparison The estimate and its quote, or the calls a comparison can use.
   * @throws ApiError
   */
  public static previewOutboundAiComparison({
    route,
    requestBody,
  }: {
    /**
     * AI route ID.
     */
    route: string,
    requestBody: AIComparisonRequest,
  }): CancelablePromise<AIComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/outbound/ai-routes/{route}/comparisons/preview',
      path: {
        'route': route,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read a comparison and its redacted pairs.
   * Requires MFA and AI content read. Runs expire after 30 minutes.
   * @returns AIComparison The comparison.
   * @throws ApiError
   */
  public static getOutboundAiComparison({
    route,
    comparison,
  }: {
    /**
     * AI route ID.
     */
    route: string,
    /**
     * Model comparison ID.
     */
    comparison: string,
  }): CancelablePromise<AIComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/ai-routes/{route}/comparisons/{comparison}',
      path: {
        'route': route,
        'comparison': comparison,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List an AI route's latest evaluations.
   * Requires MFA and read scope. Newest first, at most 100, without their samples.
   * @returns OutboundAIEvaluationList The route's evaluations.
   * @throws ApiError
   */
  public static listOutboundAiEvaluations({
    route,
  }: {
    /**
     * UUID of the AI route whose target is evaluated.
     */
    route: string,
  }): CancelablePromise<OutboundAIEvaluationList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/ai-routes/{route}/evaluations',
      path: {
        'route': route,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Evaluate an AI route target before a canary.
   * Requires MFA and deploy-write scope. The outbound gateway replays the route's first target's latest captured OpenAI chat completions and Responses calls on the target and asks the judge model which answer is better, in a random order. The evaluation passes when losses and candidate errors are at most max_loss_rate percent of the sample; a passing evaluation starts its canary, if it has one, unless the route already has an active canary or the target changed. Candidate and judge calls are metered and capped under the caller evaluation. The first target's integration needs request_log_content.
   * @returns OutboundAIEvaluation The pending evaluation.
   * @throws ApiError
   */
  public static createOutboundAiEvaluation({
    route,
    requestBody,
  }: {
    /**
     * UUID of the AI route whose target is evaluated.
     */
    route: string,
    requestBody: CreateOutboundAIEvaluationRequest,
  }): CancelablePromise<OutboundAIEvaluation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/outbound/ai-routes/{route}/evaluations',
      path: {
        'route': route,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        429: `The route reached its evaluations for the UTC day.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read an AI evaluation and its samples.
   * Requires MFA and read scope. Evaluations are kept for 30 days.
   * @returns OutboundAIEvaluation The evaluation.
   * @throws ApiError
   */
  public static getOutboundAiEvaluation({
    evaluation,
  }: {
    /**
     * UUID of the evaluation.
     */
    evaluation: string,
  }): CancelablePromise<OutboundAIEvaluation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/ai-evaluations/{evaluation}',
      path: {
        'evaluation': evaluation,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List the account's managed AI prompts.
   * Requires MFA and read scope. Returns each prompt with its live, previous live and latest versions and its canary.
   * @returns OutboundAIPromptList The prompts.
   * @throws ApiError
   */
  public static listOutboundAiPrompts(): CancelablePromise<OutboundAIPromptList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/ai-prompts',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read a managed AI prompt.
   * Requires MFA and read scope. Apps call a prompt with POST $GREGALE_OUTBOUND_URL/p/{prompt}.
   * @returns OutboundAIPrompt The prompt.
   * @throws ApiError
   */
  public static getOutboundAiPrompt({
    prompt,
  }: {
    /**
     * Name of the managed AI prompt, a DNS label.
     */
    prompt: string,
  }): CancelablePromise<OutboundAIPrompt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/ai-prompts/{prompt}',
      path: {
        'prompt': prompt,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Delete a managed AI prompt.
   * Requires MFA and deploy-write scope. Deletes its versions, canary and evaluations; calls to it then answer 404.
   * @returns void
   * @throws ApiError
   */
  public static deleteOutboundAiPrompt({
    prompt,
  }: {
    /**
     * Name of the managed AI prompt, a DNS label.
     */
    prompt: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/outbound/ai-prompts/{prompt}',
      path: {
        'prompt': prompt,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List a managed AI prompt's versions.
   * Requires MFA and read scope. Newest first, without their messages.
   * @returns OutboundAIPromptVersionList The versions.
   * @throws ApiError
   */
  public static listOutboundAiPromptVersions({
    prompt,
  }: {
    /**
     * Name of the managed AI prompt, a DNS label.
     */
    prompt: string,
  }): CancelablePromise<OutboundAIPromptVersionList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/ai-prompts/{prompt}/versions',
      path: {
        'prompt': prompt,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Push a managed AI prompt version.
   * Requires MFA and deploy-write scope. Stores an immutable version, creating the prompt on its first version, which becomes live. A later version is live only when live is true. A push identical to the latest version stores nothing and answers 200 with created false. {{name}} placeholders in message content are replaced by the call's variables or the version's defaults as plain text. The target is an openai-format route, or a managed AI integration an openai-format route accepts, with a model. Each prompt keeps 200 versions; prompts per account follow the plan.
   * @returns PushOutboundAIPromptVersionResponse The new version.
   * @throws ApiError
   */
  public static pushOutboundAiPromptVersion({
    prompt,
    requestBody,
  }: {
    /**
     * Name of the managed AI prompt, a DNS label.
     */
    prompt: string,
    requestBody: PushOutboundAIPromptVersionRequest,
  }): CancelablePromise<PushOutboundAIPromptVersionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/outbound/ai-prompts/{prompt}/versions',
      path: {
        'prompt': prompt,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        429: `The account reached its plan's managed prompt limit.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read a managed AI prompt version.
   * Requires MFA and read scope. Returns its messages, variables, defaults, target and params.
   * @returns OutboundAIPromptVersion The version.
   * @throws ApiError
   */
  public static getOutboundAiPromptVersion({
    prompt,
    version,
  }: {
    /**
     * Name of the managed AI prompt, a DNS label.
     */
    prompt: string,
    /**
     * The version number.
     */
    version: number,
  }): CancelablePromise<OutboundAIPromptVersion> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/ai-prompts/{prompt}/versions/{version}',
      path: {
        'prompt': prompt,
        'version': version,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Make a managed AI prompt version live.
   * Requires MFA and deploy-write scope. The old live version becomes the previous one and any canary ends.
   * @returns OutboundAIPrompt The prompt with the chosen version live.
   * @throws ApiError
   */
  public static setOutboundAiPromptLive({
    prompt,
    requestBody,
  }: {
    /**
     * Name of the managed AI prompt, a DNS label.
     */
    prompt: string,
    requestBody: PutOutboundAIPromptLiveRequest,
  }): CancelablePromise<OutboundAIPrompt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/outbound/ai-prompts/{prompt}/live',
      path: {
        'prompt': prompt,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Roll a managed AI prompt back.
   * Requires MFA and deploy-write scope. Makes the previous live version live again and ends any canary.
   * @returns OutboundAIPrompt The prompt with its previous live version back.
   * @throws ApiError
   */
  public static rollBackOutboundAiPrompt({
    prompt,
  }: {
    /**
     * Name of the managed AI prompt, a DNS label.
     */
    prompt: string,
  }): CancelablePromise<OutboundAIPrompt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/outbound/ai-prompts/{prompt}/rollback',
      path: {
        'prompt': prompt,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Start or replace a managed AI prompt canary.
   * Requires MFA and deploy-write scope. Sends percent of unpinned calls to a version that is not live, chosen per X-Gregale-AI-Session, else X-Gregale-AI-User, else at random. The outbound gateway rolls it back with the route canary rule.
   * @returns OutboundAIPromptCanary The canary.
   * @throws ApiError
   */
  public static setOutboundAiPromptCanary({
    prompt,
    requestBody,
  }: {
    /**
     * Name of the managed AI prompt, a DNS label.
     */
    prompt: string,
    requestBody: PutOutboundAIPromptCanaryRequest,
  }): CancelablePromise<OutboundAIPromptCanary> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/outbound/ai-prompts/{prompt}/canary',
      path: {
        'prompt': prompt,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Stop a managed AI prompt canary.
   * Requires MFA and deploy-write scope. The live version keeps serving.
   * @returns void
   * @throws ApiError
   */
  public static deleteOutboundAiPromptCanary({
    prompt,
  }: {
    /**
     * Name of the managed AI prompt, a DNS label.
     */
    prompt: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/outbound/ai-prompts/{prompt}/canary',
      path: {
        'prompt': prompt,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Promote a managed AI prompt canary.
   * Requires MFA and deploy-write scope. Makes the canary's version live and ends the canary.
   * @returns OutboundAIPrompt The prompt with the canary's version live.
   * @throws ApiError
   */
  public static promoteOutboundAiPromptCanary({
    prompt,
  }: {
    /**
     * Name of the managed AI prompt, a DNS label.
     */
    prompt: string,
  }): CancelablePromise<OutboundAIPrompt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/outbound/ai-prompts/{prompt}/canary/promote',
      path: {
        'prompt': prompt,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read a managed AI prompt's per-version stats.
   * Requires MFA and read scope. Returns each version's settled attempts, errors, mean time to first byte, cost and good and bad feedback over the last 24 hours.
   * @returns OutboundAIPromptStats The stats.
   * @throws ApiError
   */
  public static getOutboundAiPromptStats({
    prompt,
  }: {
    /**
     * Name of the managed AI prompt, a DNS label.
     */
    prompt: string,
  }): CancelablePromise<OutboundAIPromptStats> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/ai-prompts/{prompt}/stats',
      path: {
        'prompt': prompt,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List a managed AI prompt's evaluations.
   * Requires MFA and read scope. Newest first, at most 100, without their cases' results.
   * @returns OutboundAIPromptEvaluationList The evaluations.
   * @throws ApiError
   */
  public static listOutboundAiPromptEvaluations({
    prompt,
  }: {
    /**
     * Name of the managed AI prompt, a DNS label.
     */
    prompt: string,
  }): CancelablePromise<OutboundAIPromptEvaluationList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/ai-prompts/{prompt}/evaluations',
      path: {
        'prompt': prompt,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Evaluate a managed AI prompt version.
   * Requires MFA and deploy-write scope. The outbound gateway renders the version and the live version for each case's variables, calls each version's target, and asks the judge model which answer is better, in a random order. It passes when losses and candidate errors are at most max_loss_rate percent of the cases; a passing evaluation starts its canary, if it has one, while the baseline is still live and the prompt has no active canary. Calls are metered and capped under the caller evaluation.
   * @returns OutboundAIPromptEvaluation The prompt evaluation, pending until the outbound gateway runs it.
   * @throws ApiError
   */
  public static createOutboundAiPromptEvaluation({
    prompt,
    requestBody,
  }: {
    /**
     * Name of the managed AI prompt, a DNS label.
     */
    prompt: string,
    requestBody: CreateOutboundAIPromptEvaluationRequest,
  }): CancelablePromise<OutboundAIPromptEvaluation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/outbound/ai-prompts/{prompt}/evaluations',
      path: {
        'prompt': prompt,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read a managed AI prompt evaluation.
   * Requires MFA and read scope. Returns each case's result; answer texts need admin or secrets:read. Evaluations are kept for 30 days.
   * @returns OutboundAIPromptEvaluation The prompt evaluation with each case's result.
   * @throws ApiError
   */
  public static getOutboundAiPromptEvaluation({
    evaluation,
  }: {
    /**
     * UUID of the prompt evaluation.
     */
    evaluation: string,
  }): CancelablePromise<OutboundAIPromptEvaluation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/ai-prompt-evaluations/{evaluation}',
      path: {
        'evaluation': evaluation,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Grant or revoke use of a managed integration by stateless Runs.
   * Requires MFA and deploy-write scope. Grants are separate from app bindings and require an enabled integration with a configured managed credential and at least one allowed route. Run tool calls are available only after the Runs broker is enabled for the deployment.
   * @returns void
   * @throws ApiError
   */
  public static setOutboundIntegrationRunsBinding({
    integration,
    requestBody,
  }: {
    /**
     * UUID of the account-owned integration whose Runs access is changing.
     */
    integration: string,
    requestBody: PutOutboundRunsBindingRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/outbound/integrations/{integration}/runs',
      path: {
        'integration': integration,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `Integration is missing a managed credential or allowed route.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read the integration's current UTC-day outbound request usage.
   * Requires MFA and read-surface scope. Counts requests admitted by the gateway, including provider calls that later fail. Usage resets at the returned UTC midnight timestamp.
   * @returns OutboundIntegrationUsageResponse Current UTC-day request count and configured limit.
   * @throws ApiError
   */
  public static getOutboundIntegrationUsage({
    integration,
  }: {
    /**
     * UUID of the integration whose current usage is being read.
     */
    integration: string,
  }): CancelablePromise<OutboundIntegrationUsageResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/outbound/integrations/{integration}/usage',
      path: {
        'integration': integration,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Delete a customer-owned managed outbound integration.
   * Requires MFA and deploy-write scope. Deletes the integration, its sealed credential, app bindings, and admission state. Operator-provisioned integrations cannot be deleted here.
   * @returns void
   * @throws ApiError
   */
  public static deleteOutboundIntegration({
    integration,
  }: {
    /**
     * UUID of a customer-owned managed integration.
     */
    integration: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/outbound/integrations/{integration}',
      path: {
        'integration': integration,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List an app's AI gateway calls by deployment.
   * Requires MFA and read scope. Each deployment with AI gateway calls in the last 14 days, latest call first, at most 50: its calls, provider errors, flagged answers, cost, tokens and mean time to first byte. Only calls made from the app's instances count; access tokens, Runs, replays and cached responses do not.
   * @returns AIDeploymentUsageList The app's deployments.
   * @throws ApiError
   */
  public static listAiDeployments({
    slug,
  }: {
    /**
     * The app whose deployments to list.
     */
    slug: string,
  }): CancelablePromise<AIDeploymentUsageList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/ai-deployments',
      path: {
        'slug': slug,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List this app's development credentials and their usage.
   * List this app's development credentials and their usage. Requires MFA and read scope.
   * @returns AIDevelopmentOverview Success: List this app's development credentials and their usage.
   * @throws ApiError
   */
  public static getAiDevelopment({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<AIDevelopmentOverview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/ai-development',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Issue an expiring credential and return its secret once.
   * Issue an expiring credential and return its secret once. Requires MFA and deploy-write scope.
   * @returns AIDevelopmentSecret Success: Issue an expiring credential and return its secret once.
   * @throws ApiError
   */
  public static issueAiDevelopmentToken({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: AIDevelopmentIssue,
  }): CancelablePromise<AIDevelopmentSecret> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/ai-development/tokens',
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Revoke a scoped credential before its next call.
   * Revoke a scoped credential before its next call. Requires MFA and deploy-write scope.
   * @returns void
   * @throws ApiError
   */
  public static revokeAiDevelopmentToken({
    slug,
    token,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * AI development token ID.
     */
    token: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/ai-development/tokens/{token}',
      path: {
        'slug': slug,
        'token': token,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Pin an immutable version of reviewed synthetic cases.
   * Pin an immutable version of reviewed synthetic cases. Requires MFA and deploy-write scope.
   * @returns AIDevelopmentSuite Success: Pin an immutable version of reviewed synthetic cases.
   * @throws ApiError
   */
  public static approveAiDevelopmentSuite({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: AIDevelopmentSuite,
  }): CancelablePromise<AIDevelopmentSuite> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/ai-development/suites',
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
        409: `code: conflict`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Verify the exact pinned version before comparing results.
   * Verify the exact pinned version before comparing results. Requires MFA and read scope.
   * @returns AIDevelopmentSuite Success: Verify the exact pinned version before comparing results.
   * @throws ApiError
   */
  public static verifyAiDevelopmentSuite({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: AIDevelopmentSuite,
  }): CancelablePromise<AIDevelopmentSuite> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/ai-development/checks',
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
        409: `code: conflict`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List task canaries for the app.
   * List task canaries for the app. Requires MFA and read scope.
   * @returns AITaskRolloutList Success: List task canaries for the app.
   * @throws ApiError
   */
  public static listAiTaskRollouts({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<AITaskRolloutList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/ai-rollouts',
      path: {
        'slug': slug,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Approve enrollment in a pinned task canary.
   * Approve enrollment in a pinned task canary. Requires MFA and deploy-write scope.
   * @returns AITaskRollout Success: Approve enrollment in a pinned task canary.
   * @throws ApiError
   */
  public static launchAiTaskRollout({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: AITaskRolloutLaunch,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<AITaskRollout> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/ai-rollouts',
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
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Forecast the sample and cost of a task canary.
   * Forecast the sample and cost of a task canary. Read-only private pilot. Requires MFA and read scope. Never starts a rollout.
   * @returns AITaskPlan Success: Forecast the sample and cost of a task canary.
   * @throws ApiError
   */
  public static planAiTaskRollout({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: AITaskPlanRequest,
  }): CancelablePromise<AITaskPlan> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/ai-rollouts/plan',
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
        409: `code: conflict`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Quote or approve a simulated support agent trial.
   * Requires MFA, deploy write and AI content read. Submit the quoted request unchanged to approve one paid job. No customer tools are invoked.
   * @returns AIAgentTrialJob Unpaid quote. Review the pins, synthetic inputs and reservation limit.
   * @throws ApiError
   */
  public static prepareAiAgentTrial({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: AIAgentTrialRequest,
  }): CancelablePromise<AIAgentTrialJob> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/ai-rollouts/trials',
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
        409: `code: conflict`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Inspect a simulated support agent trial.
   * Requires MFA, read and AI content read. Reports expire after one day.
   * @returns AIAgentTrialJob Trial state and redacted evidence when complete.
   * @throws ApiError
   */
  public static getAiAgentTrial({
    slug,
    trial,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Agent trial ID.
     */
    trial: string,
  }): CancelablePromise<AIAgentTrialJob> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/ai-rollouts/trials/{trial}',
      path: {
        'slug': slug,
        'trial': trial,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Resolve the deployment and revisions for an agent rehearsal.
   * Resolve the deployment and revisions for an agent rehearsal. Read-only private pilot. Requires MFA and read scope. Never starts a rollout.
   * @returns AITaskAgentPins Success: Resolve the deployment and revisions for an agent rehearsal.
   * @throws ApiError
   */
  public static getAiTaskAgentPins({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: AITaskRolloutConfig,
  }): CancelablePromise<AITaskAgentPins> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/ai-rollouts/agent-pins',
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
        409: `code: conflict`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Review a task canary decision and live evidence.
   * Review a task canary decision and live evidence. Requires MFA and read scope.
   * @returns AITaskRolloutReview Success: Review a task canary decision and live evidence.
   * @throws ApiError
   */
  public static reviewAiTaskRollout({
    slug,
    rollout,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * AI task rollout ID.
     */
    rollout: string,
  }): CancelablePromise<AITaskRolloutReview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/ai-rollouts/{rollout}',
      path: {
        'slug': slug,
        'rollout': rollout,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Promote a reviewed revision or stop new candidate assignments.
   * Promote a reviewed revision or stop new candidate assignments. Requires MFA and deploy-write scope.
   * @returns AITaskRollout Success: Promote a reviewed revision or stop new candidate assignments.
   * @throws ApiError
   */
  public static decideAiTaskRollout({
    slug,
    rollout,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * AI task rollout ID.
     */
    rollout: string,
    requestBody: AITaskRolloutDecision,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<AITaskRollout> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/ai-rollouts/{rollout}/decision',
      path: {
        'slug': slug,
        'rollout': rollout,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List the active studies for this app.
   * List the active studies for this app. Requires MFA and read scope.
   * @returns AITaskStudyList Success: List the active studies for this app.
   * @throws ApiError
   */
  public static listAiTaskStudies({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<AITaskStudyList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/ai-task-studies',
      path: {
        'slug': slug,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Pin a pair of routes and thresholds for one task type.
   * Pin a pair of routes and thresholds for one task type. Requires MFA and deploy-write scope.
   * @returns AITaskStudy Success: Pin a pair of routes and thresholds for one task type.
   * @throws ApiError
   */
  public static createAiTaskStudy({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: AITaskConfig,
  }): CancelablePromise<AITaskStudy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/ai-task-studies',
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
        409: `code: conflict`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Compare AI spend and task outcomes by assigned route.
   * Compare AI spend and task outcomes by assigned route. Requires MFA and read scope.
   * @returns AITaskReport Success: Compare AI spend and task outcomes by assigned route.
   * @throws ApiError
   */
  public static getAiTaskReport({
    slug,
    study,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * AI task study ID.
     */
    study: string,
  }): CancelablePromise<AITaskReport> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/ai-task-studies/{study}',
      path: {
        'slug': slug,
        'study': study,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Assign one task UUID to a stable route and trace.
   * Assign one task UUID to a stable route and trace. Requires MFA and deploy-write scope.
   * @returns AITaskAssignment Success: Assign one task UUID to a stable route and trace.
   * @throws ApiError
   */
  public static startAiTask({
    slug,
    study,
    task,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * AI task study ID.
     */
    study: string,
    /**
     * Task ID within the study.
     */
    task: string,
  }): CancelablePromise<AITaskAssignment> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/ai-task-studies/{study}/tasks/{task}',
      path: {
        'slug': slug,
        'study': study,
        'task': task,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Record one immutable terminal event.
   * Record one immutable terminal event. Requires MFA and deploy-write scope.
   * @returns void
   * @throws ApiError
   */
  public static reportAiTaskOutcome({
    slug,
    study,
    task,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * AI task study ID.
     */
    study: string,
    /**
     * Task ID within the study.
     */
    task: string,
    requestBody: AITaskOutcome,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/ai-task-studies/{study}/tasks/{task}/outcome',
      path: {
        'slug': slug,
        'study': study,
        'task': task,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List an app's AI gateway access tokens.
   * Requires MFA and read scope. Newest first, without their secrets.
   * @returns OutboundAIAccessTokenList The app's tokens.
   * @throws ApiError
   */
  public static listOutboundAiAccessTokens({
    slug,
  }: {
    /**
     * The app the tokens act as.
     */
    slug: string,
  }): CancelablePromise<OutboundAIAccessTokenList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/ai-access-tokens',
      path: {
        'slug': slug,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Issue an AI gateway access token for an app.
   * Requires MFA and deploy-write scope. A caller outside Gregale, such as local development, CI or a notebook, sets its SDK's base URL to the AI gateway's public host and puts the token where the SDK puts its API key (Authorization Bearer, x-api-key, x-goog-api-key or api-key). Its calls are the app's: the app's bindings, guardrails, caps and content policy apply. The secret is returned only in this response. An app holds at most 20 live tokens.
   * @returns CreatedOutboundAIAccessToken The token and its secret.
   * @throws ApiError
   */
  public static createOutboundAiAccessToken({
    slug,
    requestBody,
  }: {
    /**
     * The app the tokens act as.
     */
    slug: string,
    requestBody: CreateOutboundAIAccessTokenRequest,
  }): CancelablePromise<CreatedOutboundAIAccessToken> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/ai-access-tokens',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        409: `The app already has a live token with this name, or holds its most live tokens.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Revoke an AI gateway access token.
   * Requires MFA and deploy-write scope. The outbound gateway may accept the token for up to 30 seconds more.
   * @returns void
   * @throws ApiError
   */
  public static revokeOutboundAiAccessToken({
    slug,
    token,
  }: {
    /**
     * The app the token acts as.
     */
    slug: string,
    /**
     * UUID of the access token.
     */
    token: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/ai-access-tokens/{token}',
      path: {
        'slug': slug,
        'token': token,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List an app's managed outbound bindings.
   * @returns OutboundAppBindingList Current app bindings, without credential material.
   * @throws ApiError
   */
  public static listOutboundAppBindings({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<OutboundAppBindingList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/outbound-bindings',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Bind an app to an existing managed outbound integration.
   * Idempotent. The integration is operator-provisioned; this request never carries a provider key.
   * @returns OutboundAppBinding Binding stored; a customer-sealed integration also needs a configured credential to serve traffic.
   * @throws ApiError
   */
  public static bindOutboundIntegration({
    slug,
    integration,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of an account-owned managed integration.
     */
    integration: string,
  }): CancelablePromise<OutboundAppBinding> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/outbound-bindings/{integration}',
      path: {
        'slug': slug,
        'integration': integration,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Narrow an app's managed outbound route policy.
   * Methods and paths must remain within the operator-approved integration policy. Requires MFA and deploy-write scope.
   * @returns void
   * @throws ApiError
   */
  public static updateOutboundBindingPolicy({
    slug,
    integration,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of an account-owned managed integration.
     */
    integration: string,
    requestBody: UpdateOutboundBindingPolicyRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/apps/{slug}/outbound-bindings/{integration}',
      path: {
        'slug': slug,
        'integration': integration,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Remove an app's managed outbound binding.
   * Idempotent; returns 204 even when the binding is already absent.
   * @returns void
   * @throws ApiError
   */
  public static unbindOutboundIntegration({
    slug,
    integration,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of an account-owned managed integration.
     */
    integration: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/outbound-bindings/{integration}',
      path: {
        'slug': slug,
        'integration': integration,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Set or clear an app binding's daily outbound request limit.
   * Requires MFA and deploy-write scope. The configured limit cannot exceed the account plan ceiling. Send null to clear the app-specific limit.
   * @returns void
   * @throws ApiError
   */
  public static setOutboundBindingDailyBudget({
    slug,
    integration,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the app's attached integration whose limit is being configured.
     */
    integration: string,
    requestBody: PutOutboundBindingDailyRequestBudgetRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/outbound-bindings/{integration}/budget',
      path: {
        'slug': slug,
        'integration': integration,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Set or clear an app's own daily AI token limit on an AI integration.
   * Requires MFA and deploy-write scope. Admission stops the app's new calls once its settled input plus output tokens reach the limit; other apps are unaffected.
   * @returns void
   * @throws ApiError
   */
  public static setOutboundBindingAiBudget({
    slug,
    integration,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the app's bound AI integration.
     */
    integration: string,
    requestBody: PutOutboundBindingAIBudgetRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/outbound-bindings/{integration}/ai-budget',
      path: {
        'slug': slug,
        'integration': integration,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Replace an app's AI guardrails on an AI integration.
   * Requires MFA and deploy-write scope. Sets per-minute request and token limits, a model allow-list and a per-request output-token ceiling; the gateway adds the ceiling to requests that name none.
   * @returns void
   * @throws ApiError
   */
  public static setOutboundBindingAiGuardrails({
    slug,
    integration,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the app's bound AI integration whose guardrails are replaced.
     */
    integration: string,
    requestBody: PutOutboundBindingAIGuardrailsRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/outbound-bindings/{integration}/ai-guardrails',
      path: {
        'slug': slug,
        'integration': integration,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_feature_gated — the account plan does not include the AI gateway; upgrade to Hobby or above.`,
        403: `code: outbound_ai_gateway_unavailable — the AI gateway is closed on this platform, or the account is not yet in its staged preview rollout.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read an app binding's current UTC-day outbound request usage.
   * Requires MFA and read-surface scope. Reports UTC-day admissions for this app-to-integration binding, including provider calls that later fail; the returned timestamp marks its reset.
   * @returns OutboundBindingUsageResponse Current UTC-day request count and effective binding limit.
   * @throws ApiError
   */
  public static getOutboundBindingUsage({
    slug,
    integration,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the app's attached integration whose usage is requested.
     */
    integration: string,
  }): CancelablePromise<OutboundBindingUsageResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/outbound-bindings/{integration}/usage',
      path: {
        'slug': slug,
        'integration': integration,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
}
