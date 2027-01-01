/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AdvanceStoredWorkflowLiveSuiteRequest } from '../models/AdvanceStoredWorkflowLiveSuiteRequest.js';
import type { ChangeHostedAgentRunMemoryRequest } from '../models/ChangeHostedAgentRunMemoryRequest.js';
import type { CheckStoredWorkflowPublicationRequest } from '../models/CheckStoredWorkflowPublicationRequest.js';
import type { CheckStoredWorkflowPublicationResponse } from '../models/CheckStoredWorkflowPublicationResponse.js';
import type { ChooseHostedAgentRunWinnerRequest } from '../models/ChooseHostedAgentRunWinnerRequest.js';
import type { CompleteWorkflowCallbackResponse } from '../models/CompleteWorkflowCallbackResponse.js';
import type { CreateHostedAgentRequest } from '../models/CreateHostedAgentRequest.js';
import type { CreateHostedAgentRunRequest } from '../models/CreateHostedAgentRunRequest.js';
import type { CreateWorkflowCallbackWebhookBindingRequest } from '../models/CreateWorkflowCallbackWebhookBindingRequest.js';
import type { DeletedHostedAgentRunMemories } from '../models/DeletedHostedAgentRunMemories.js';
import type { HostedAgent } from '../models/HostedAgent.js';
import type { HostedAgentApproval } from '../models/HostedAgentApproval.js';
import type { HostedAgentApprovalList } from '../models/HostedAgentApprovalList.js';
import type { HostedAgentDecision } from '../models/HostedAgentDecision.js';
import type { HostedAgentList } from '../models/HostedAgentList.js';
import type { HostedAgentOutputs } from '../models/HostedAgentOutputs.js';
import type { HostedAgentRun } from '../models/HostedAgentRun.js';
import type { HostedAgentRunEventContent } from '../models/HostedAgentRunEventContent.js';
import type { HostedAgentRunEventList } from '../models/HostedAgentRunEventList.js';
import type { HostedAgentRunFailures } from '../models/HostedAgentRunFailures.js';
import type { HostedAgentRunList } from '../models/HostedAgentRunList.js';
import type { HostedAgentRunMemory } from '../models/HostedAgentRunMemory.js';
import type { HostedAgentRunMemoryList } from '../models/HostedAgentRunMemoryList.js';
import type { HostedAgentStats } from '../models/HostedAgentStats.js';
import type { HostedAgentVersion } from '../models/HostedAgentVersion.js';
import type { HostedAgentVersionSpec } from '../models/HostedAgentVersionSpec.js';
import type { InjectWorkflowEventRequest } from '../models/InjectWorkflowEventRequest.js';
import type { InjectWorkflowEventResponse } from '../models/InjectWorkflowEventResponse.js';
import type { ListStoredWorkflowLiveBaselinesResponse } from '../models/ListStoredWorkflowLiveBaselinesResponse.js';
import type { ListStoredWorkflowLiveSuitesResponse } from '../models/ListStoredWorkflowLiveSuitesResponse.js';
import type { ListStoredWorkflowLiveVerificationsResponse } from '../models/ListStoredWorkflowLiveVerificationsResponse.js';
import type { ListStoredWorkflowRevisionsResponse } from '../models/ListStoredWorkflowRevisionsResponse.js';
import type { ListStoredWorkflowsResponse } from '../models/ListStoredWorkflowsResponse.js';
import type { ListTenantWorkflowSchedulesResponse } from '../models/ListTenantWorkflowSchedulesResponse.js';
import type { ListWorkflowCallbacksResponse } from '../models/ListWorkflowCallbacksResponse.js';
import type { ListWorkflowResumesResponse } from '../models/ListWorkflowResumesResponse.js';
import type { ListWorkflowRunsResponse } from '../models/ListWorkflowRunsResponse.js';
import type { ListWorkflowScheduleOccurrencesResponse } from '../models/ListWorkflowScheduleOccurrencesResponse.js';
import type { ListWorkflowSchedulesResponse } from '../models/ListWorkflowSchedulesResponse.js';
import type { ListWorkflowStepAttemptsResponse } from '../models/ListWorkflowStepAttemptsResponse.js';
import type { ListWorkflowStepsResponse } from '../models/ListWorkflowStepsResponse.js';
import type { PromoteStoredWorkflowLiveBaselineRequest } from '../models/PromoteStoredWorkflowLiveBaselineRequest.js';
import type { PublishStoredWorkflowRequest } from '../models/PublishStoredWorkflowRequest.js';
import type { RestoreStoredWorkflowRevisionRequest } from '../models/RestoreStoredWorkflowRevisionRequest.js';
import type { ResumeStoredWorkflowFailurePauseRequest } from '../models/ResumeStoredWorkflowFailurePauseRequest.js';
import type { ResumeWorkflowRunRequest } from '../models/ResumeWorkflowRunRequest.js';
import type { RetireStoredWorkflowLiveBaselineRequest } from '../models/RetireStoredWorkflowLiveBaselineRequest.js';
import type { RunStoredWorkflowTestsRequest } from '../models/RunStoredWorkflowTestsRequest.js';
import type { SaveStoredWorkflowDraftRequest } from '../models/SaveStoredWorkflowDraftRequest.js';
import type { SaveStoredWorkflowLiveSuiteRequest } from '../models/SaveStoredWorkflowLiveSuiteRequest.js';
import type { SaveStoredWorkflowTestSuiteRequest } from '../models/SaveStoredWorkflowTestSuiteRequest.js';
import type { SetStoredWorkflowEnabledRequest } from '../models/SetStoredWorkflowEnabledRequest.js';
import type { SetStoredWorkflowFailurePolicyRequest } from '../models/SetStoredWorkflowFailurePolicyRequest.js';
import type { SetStoredWorkflowPublishPolicyRequest } from '../models/SetStoredWorkflowPublishPolicyRequest.js';
import type { SimulateStoredWorkflowRequest } from '../models/SimulateStoredWorkflowRequest.js';
import type { SimulateStoredWorkflowResponse } from '../models/SimulateStoredWorkflowResponse.js';
import type { StartStoredWorkflowLiveSuiteRequest } from '../models/StartStoredWorkflowLiveSuiteRequest.js';
import type { StartStoredWorkflowLiveVerificationRequest } from '../models/StartStoredWorkflowLiveVerificationRequest.js';
import type { StoredWorkflowFailurePolicyResponse } from '../models/StoredWorkflowFailurePolicyResponse.js';
import type { StoredWorkflowHealthResponse } from '../models/StoredWorkflowHealthResponse.js';
import type { StoredWorkflowLiveBaseline } from '../models/StoredWorkflowLiveBaseline.js';
import type { StoredWorkflowLiveBaselineHistory } from '../models/StoredWorkflowLiveBaselineHistory.js';
import type { StoredWorkflowLiveBaselineRetirement } from '../models/StoredWorkflowLiveBaselineRetirement.js';
import type { StoredWorkflowLiveSuite } from '../models/StoredWorkflowLiveSuite.js';
import type { StoredWorkflowLiveSuiteComparison } from '../models/StoredWorkflowLiveSuiteComparison.js';
import type { StoredWorkflowLiveVerification } from '../models/StoredWorkflowLiveVerification.js';
import type { StoredWorkflowPublishPolicy } from '../models/StoredWorkflowPublishPolicy.js';
import type { StoredWorkflowResponse } from '../models/StoredWorkflowResponse.js';
import type { StoredWorkflowRevisionResponse } from '../models/StoredWorkflowRevisionResponse.js';
import type { StoredWorkflowTestReport } from '../models/StoredWorkflowTestReport.js';
import type { TenantWorkflowScheduleResponse } from '../models/TenantWorkflowScheduleResponse.js';
import type { UpdateTenantWorkflowScheduleRequest } from '../models/UpdateTenantWorkflowScheduleRequest.js';
import type { ValidateStoredWorkflowRequest } from '../models/ValidateStoredWorkflowRequest.js';
import type { ValidateStoredWorkflowResponse } from '../models/ValidateStoredWorkflowResponse.js';
import type { WorkflowAgentSession } from '../models/WorkflowAgentSession.js';
import type { WorkflowAgentSessionOptions } from '../models/WorkflowAgentSessionOptions.js';
import type { WorkflowAgentSessionSummary } from '../models/WorkflowAgentSessionSummary.js';
import type { WorkflowAgentTurn } from '../models/WorkflowAgentTurn.js';
import type { WorkflowCallbackWebhookBindingResponse } from '../models/WorkflowCallbackWebhookBindingResponse.js';
import type { WorkflowQueuedRunCancelRequest } from '../models/WorkflowQueuedRunCancelRequest.js';
import type { WorkflowQueuedRunCancelResponse } from '../models/WorkflowQueuedRunCancelResponse.js';
import type { WorkflowRunDiagnosticsResponse } from '../models/WorkflowRunDiagnosticsResponse.js';
import type { WorkflowRunResponse } from '../models/WorkflowRunResponse.js';
import type { WorkflowRunStartLookupResponse } from '../models/WorkflowRunStartLookupResponse.js';
import type { WorkflowSchedulePreviewResponse } from '../models/WorkflowSchedulePreviewResponse.js';
import type { WorkflowScheduleReplayRequest } from '../models/WorkflowScheduleReplayRequest.js';
import type { WorkflowScheduleReplayResponse } from '../models/WorkflowScheduleReplayResponse.js';
import type { CancelablePromise } from '../core/CancelablePromise.js';
import { OpenAPI } from '../core/OpenAPI.js';
import { request as __request } from '../core/request.js';
export class WorkflowsService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * List schedules this tenant may customize for a linked app.
   * Requires platform_tenant:stored_workflows:read. Results include only live published schedule triggers that the app owner marked tenant_configurable. Version zero means the tenant still uses the published defaults.
   * @returns ListTenantWorkflowSchedulesResponse Tenant-visible schedules and their current versions.
   * @throws ApiError
   */
  public static listPlatformTenantSelfWorkflowSchedules({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ListTenantWorkflowSchedulesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/platform-tenant-self/apps/{slug}/workflows/schedules',
      path: {
        'slug': slug,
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
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Preview fire times and catch-up for this tenant's schedule.
   * Read-only simulation using this tenant's effective schedule and durable cursor. Fire times follow Gregale daylight-saving rules. No run is admitted or cursor changed.
   * @returns WorkflowSchedulePreviewResponse Read-only schedule simulation.
   * @throws ApiError
   */
  public static getPlatformTenantSelfWorkflowSchedulePreview({
    slug,
    name,
    at,
    since,
    count = 5,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Tenant-configurable schedule workflow from the live deployment.
     */
    name: string,
    /**
     * Hypothetical evaluator time in RFC3339; defaults to now and is bounded to five years in either direction.
     */
    at?: string,
    /**
     * Simulated prior evaluation time, useful for reviewing missed-fire catch-up. Defaults to the durable tenant cursor.
     */
    since?: string,
    /**
     * Upcoming occurrences to return.
     */
    count?: number,
  }): CancelablePromise<WorkflowSchedulePreviewResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/platform-tenant-self/apps/{slug}/workflows/schedules/{name}/preview',
      path: {
        'slug': slug,
        'name': name,
      },
      query: {
        'at': at,
        'since': since,
        'count': count,
      },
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
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Set this tenant's cadence for an opted-in workflow.
   * Requires platform_tenant:stored_workflows:manage. expected_version is zero
   * to create a tenant override and otherwise must match the current version.
   * A stale version returns 409. Omitting timezone or overlap keeps the
   * published defaults; enabled defaults to true. The tenant controls only
   * its own cadence, timezone, overlap behavior, and enabled state. Input,
   * workflow steps, credentials, and app concurrency remain app-owned.
   * Existing runs keep their admitted definition.
   *
   * @returns TenantWorkflowScheduleResponse The updated tenant schedule and its new version.
   * @throws ApiError
   */
  public static updatePlatformTenantSelfWorkflowSchedule({
    slug,
    name,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Name of an opted-in schedule workflow from the live deployment.
     */
    name: string,
    /**
     * The tenant's complete schedule settings and the version currently observed by the caller.
     */
    requestBody: UpdateTenantWorkflowScheduleRequest,
  }): CancelablePromise<TenantWorkflowScheduleResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/platform-tenant-self/apps/{slug}/workflows/schedules/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * List drafts and published stored workflows, including YAML definitions.
   * @returns ListStoredWorkflowsResponse listStoredWorkflows result.
   * @throws ApiError
   */
  public static listStoredWorkflows({
    slug,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Project environment slug. Omitted or production is production. A stage's stored workflows are its own; it runs its manual and schedule workflows on its own deployment. A workflow is reached only through its own environment.
     */
    environment?: string,
  }): CancelablePromise<ListStoredWorkflowsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/stored',
      path: {
        'slug': slug,
      },
      query: {
        'environment': environment,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        422: `code: stored_workflow_invalid | validation_failed — the definition, revision, or request fields are invalid.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Simulate stored workflow data flow with sample input and successful action mocks.
   * Returns a deterministic hypothetical trace without saving a definition,
   * creating runs, invoking handlers, publishing events or calling integrations.
   * Requires ownership, MFA and read scope. Works without a live deployment
   * or enabled workflow runtime. Definition validation uses the account plan
   * and checks managed integration bindings without opening credentials.
   * Missing action results block dependent steps. Waits remain unresolved;
   * failure and timeout outcomes cannot be injected. Action mocks using the
   * reserved exact {"timeout":true} output with an on_timeout route return
   * 400. Loop mocks form a
   * sequential prefix. A complete trace means all roots resolved or skipped
   * under the supplied successful mocks, not that live execution will succeed.
   * Limits: 3 MiB request, 1 MiB definition and each sample value, 128 roots,
   * 1024 trace entries and 4 MiB response, plus existing loop bounds.
   * Invalid definitions return 200 with definition_valid=false and no trace.
   *
   * @returns SimulateStoredWorkflowResponse Definition validation and the bounded hypothetical execution trace.
   * @throws ApiError
   */
  public static simulateStoredWorkflow({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Candidate definition, workflow input and hypothetical successful action results.
     */
    requestBody: SimulateStoredWorkflowRequest,
  }): CancelablePromise<SimulateStoredWorkflowResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/stored:simulate',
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
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Validate a definition without saving it or executing any steps.
   * @returns ValidateStoredWorkflowResponse validateStoredWorkflow result.
   * @throws ApiError
   */
  public static validateStoredWorkflow({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: ValidateStoredWorkflowRequest,
  }): CancelablePromise<ValidateStoredWorkflowResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/stored:validate',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        422: `code: stored_workflow_invalid | validation_failed — the definition, revision, or request fields are invalid.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Read a stored workflow draft and its published definition.
   * @returns StoredWorkflowResponse getStoredWorkflow result.
   * @throws ApiError
   */
  public static getStoredWorkflow({
    slug,
    name,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow name, shared with workflow run endpoints.
     */
    name: string,
    /**
     * Project environment slug. Omitted or production is production. A stage's stored workflows are its own; it runs its manual and schedule workflows on its own deployment. A workflow is reached only through its own environment.
     */
    environment?: string,
  }): CancelablePromise<StoredWorkflowResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/stored/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      query: {
        'environment': environment,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        422: `code: stored_workflow_invalid | validation_failed — the definition, revision, or request fields are invalid.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Save a draft with optimistic version checking; running definitions stay unchanged.
   * @returns StoredWorkflowResponse saveStoredWorkflowDraft result.
   * @throws ApiError
   */
  public static saveStoredWorkflowDraft({
    slug,
    name,
    requestBody,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow name, shared with workflow run endpoints.
     */
    name: string,
    requestBody: SaveStoredWorkflowDraftRequest,
    /**
     * Project environment slug. Omitted or production is production. A stage's stored workflows are its own; it runs its manual and schedule workflows on its own deployment. A workflow is reached only through its own environment.
     */
    environment?: string,
  }): CancelablePromise<StoredWorkflowResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/workflows/stored/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      query: {
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        422: `code: stored_workflow_invalid | validation_failed — the definition, revision, or request fields are invalid.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Remove a dashboard definition; restoring YAML ownership requires explicit confirmation.
   * @returns void
   * @throws ApiError
   */
  public static deleteStoredWorkflow({
    slug,
    name,
    expectedVersion,
    environment,
    restoreManifest = false,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow name, shared with workflow run endpoints.
     */
    name: string,
    /**
     * Revision returned by the most recent read or save.
     */
    expectedVersion: number,
    /**
     * Project environment slug. Omitted or production is production. A stage's stored workflows are its own; it runs its manual and schedule workflows on its own deployment. A workflow is reached only through its own environment.
     */
    environment?: string,
    /**
     * Explicitly return ownership to the current YAML definition after deletion.
     */
    restoreManifest?: boolean,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/workflows/stored/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      query: {
        'environment': environment,
        'expected_version': expectedVersion,
        'restore_manifest': restoreManifest,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        422: `code: stored_workflow_invalid | validation_failed — the definition, revision, or request fields are invalid.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Inspect failure pause policy and resume preview.
   * Returns aggregate terminal outcomes since monitoring began or resumed, current pause generation, active run counts, retained event count and the latest 100 pause/resume transitions. Counts are advisory; no run payloads or error messages are included.
   * @returns StoredWorkflowFailurePolicyResponse Current monitoring policy, failure pause, retained work preview and recent transitions.
   * @throws ApiError
   */
  public static getStoredWorkflowFailurePolicy({
    slug,
    name,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Published stored workflow whose failure admission guard is inspected or changed.
     */
    name: string,
  }): CancelablePromise<StoredWorkflowFailurePolicyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/stored/{name}/failure-policy',
      path: {
        'slug': slug,
        'name': name,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code stored_workflow_failure_policy_conflict; reload failure guard state before a conflicting operation.`,
        422: `code: stored_workflow_invalid | validation_failed — the definition, revision, or request fields are invalid.`,
      },
    });
  }
  /**
   * Configure automatic pausing after repeated failures.
   * Opt-in policy for a published YAML or dashboard stored workflow; requires deploy write scope. Compare-and-set expected_version starts at zero. Scheduler ticks latch a runtime pause when both failure count and minimum completed-run count are met. Policy edits, disabling monitoring, publishing, and ordinary enabled changes do not clear an existing failure pause.
   * @returns StoredWorkflowFailurePolicyResponse Updated failure monitoring configuration with the current independent admission guard.
   * @throws ApiError
   */
  public static setStoredWorkflowFailurePolicy({
    slug,
    name,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Published stored workflow whose failure admission guard is inspected or changed.
     */
    name: string,
    requestBody: SetStoredWorkflowFailurePolicyRequest,
  }): CancelablePromise<StoredWorkflowFailurePolicyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/workflows/stored/{name}/failure-policy',
      path: {
        'slug': slug,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code stored_workflow_failure_policy_conflict; the expected failure policy version changed.`,
        422: `code: stored_workflow_invalid | validation_failed — the definition, revision, or request fields are invalid.`,
      },
    });
  }
  /**
   * Explicitly clear a failure pause after inspecting retained work.
   * Requires deploy write scope and the current positive pause generation. Starts a fresh monitoring epoch and re-arms schedules without catch-up for the paused interval. Existing runs continue and captured events remain subject to their routing retention; events received without an eligible recipient are not replayed. This action does not change manual pause intent.
   * @returns StoredWorkflowFailurePolicyResponse Explicitly resumed guard state with fresh monitoring counts and transition history.
   * @throws ApiError
   */
  public static resumeStoredWorkflowFailurePause({
    slug,
    name,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Published stored workflow whose current failure pause is explicitly resumed.
     */
    name: string,
    requestBody: ResumeStoredWorkflowFailurePauseRequest,
  }): CancelablePromise<StoredWorkflowFailurePolicyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/stored/{name}/failure-policy/resume',
      path: {
        'slug': slug,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code stored_workflow_failure_policy_conflict; the reviewed pause generation is stale or no pause remains.`,
        422: `code: stored_workflow_invalid | validation_failed — the definition, revision, or request fields are invalid.`,
      },
    });
  }
  /**
   * Get bounded execution health for one stored workflow.
   * Returns run counts by status, the completed-run success rate, median
   * and p95 duration, recent run identities and the most common failed
   * steps. Inputs, outputs, and error text are never included. The default
   * window is the previous seven days; the maximum window is 30 days.
   * created_after and created_before are inclusive RFC3339 timestamps, and
   * created_before may not be in the future. Failed loop items are grouped
   * under their parent step; at most ten failed steps are returned.
   *
   * @returns StoredWorkflowHealthResponse Safe operational summary for the selected stored workflow and time window.
   * @throws ApiError
   */
  public static getStoredWorkflowHealth({
    slug,
    name,
    createdAfter,
    createdBefore,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow whose recent execution health is summarized.
     */
    name: string,
    /**
     * Inclusive start of the summary window; defaults to seven days before created_before or now.
     */
    createdAfter?: string,
    /**
     * Inclusive end of the summary window; defaults to now.
     */
    createdBefore?: string,
  }): CancelablePromise<StoredWorkflowHealthResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/stored/{name}/health',
      path: {
        'slug': slug,
        'name': name,
      },
      query: {
        'created_after': createdAfter,
        'created_before': createdBefore,
      },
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
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * List published stored workflow revisions, newest first.
   * @returns ListStoredWorkflowRevisionsResponse Immutable published definitions and pagination metadata.
   * @throws ApiError
   */
  public static listStoredWorkflowRevisions({
    slug,
    name,
    environment,
    limit = 50,
    offset,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow whose immutable published revisions are listed.
     */
    name: string,
    /**
     * Project environment slug. Omitted or production is production. A stage's stored workflows are its own; it runs its manual and schedule workflows on its own deployment. A workflow is reached only through its own environment.
     */
    environment?: string,
    /**
     * Maximum number of revisions to return (1–100; defaults to 50).
     */
    limit?: number,
    /**
     * Number of newest revisions to skip before returning results (maximum 2147483647).
     */
    offset?: number,
  }): CancelablePromise<ListStoredWorkflowRevisionsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/stored/{name}/revisions',
      path: {
        'slug': slug,
        'name': name,
      },
      query: {
        'environment': environment,
        'limit': limit,
        'offset': offset,
      },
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
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Read one immutable published stored workflow revision.
   * @returns StoredWorkflowRevisionResponse The selected published definition and its canonical hash.
   * @throws ApiError
   */
  public static getStoredWorkflowRevision({
    slug,
    name,
    version,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow that owns the requested published revision.
     */
    name: string,
    /**
     * Published revision identifier returned by the revision list.
     */
    version: number,
    /**
     * Project environment slug. Omitted or production is production. A stage's stored workflows are its own; it runs its manual and schedule workflows on its own deployment. A workflow is reached only through its own environment.
     */
    environment?: string,
  }): CancelablePromise<StoredWorkflowRevisionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/stored/{name}/revisions/{version}',
      path: {
        'slug': slug,
        'name': name,
        'version': version,
      },
      query: {
        'environment': environment,
      },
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
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Restore a published revision as a new draft using optimistic version checking.
   * Copies the selected immutable revision into the stored workflow's draft. It
   * does not publish the copy or change running and accepted workflows.
   * Send expected_version from the latest stored workflow read; use zero when
   * creating a draft after the stored workflow was deleted. YAML ownership still
   * requires explicit takeover when the restored draft is later published.
   *
   * @returns StoredWorkflowResponse The updated stored workflow draft; publishing remains a separate operation.
   * @throws ApiError
   */
  public static restoreStoredWorkflowRevision({
    slug,
    name,
    version,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow that receives the restored draft.
     */
    name: string,
    /**
     * Published revision to copy into the current draft.
     */
    version: number,
    requestBody: RestoreStoredWorkflowRevisionRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<StoredWorkflowResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/stored/{name}/revisions/{version}/restore',
      path: {
        'slug': slug,
        'name': name,
        'version': version,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        422: `code: stored_workflow_invalid | validation_failed — the definition, revision, or request fields are invalid.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Inspect required publishing checks.
   * @returns StoredWorkflowPublishPolicy Publishing policy currently configured for this app.
   * @throws ApiError
   */
  public static getStoredWorkflowPublishPolicy({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<StoredWorkflowPublishPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/stored:publish-policy',
      path: {
        'slug': slug,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        422: `code: stored_workflow_invalid | validation_failed — the definition, revision, or request fields are invalid.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Set required publishing checks using admin scope and the current policy version.
   * @returns StoredWorkflowPublishPolicy Publishing policy after the requested versioned update.
   * @throws ApiError
   */
  public static setStoredWorkflowPublishPolicy({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SetStoredWorkflowPublishPolicyRequest,
  }): CancelablePromise<StoredWorkflowPublishPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/workflows/stored:publish-policy',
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
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        422: `code: stored_workflow_invalid | validation_failed — the definition, revision, or request fields are invalid.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Save or clear reusable test data using the current draft version.
   * @returns StoredWorkflowResponse Versioned saved test data.
   * @throws ApiError
   */
  public static saveStoredWorkflowTestSuite({
    slug,
    name,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow whose reusable test suite is replaced or cleared.
     */
    name: string,
    requestBody: SaveStoredWorkflowTestSuiteRequest,
  }): CancelablePromise<StoredWorkflowResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/workflows/stored/{name}/tests',
      path: {
        'slug': slug,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        422: `code: stored_workflow_invalid | validation_failed — the definition, revision, or request fields are invalid.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Simulate all saved cases against the saved draft and retain safe results.
   * @returns StoredWorkflowTestReport Case and assertion summaries without payloads or publishing authority.
   * @throws ApiError
   */
  public static runStoredWorkflowTests({
    slug,
    name,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow whose saved test cases are simulated.
     */
    name: string,
    requestBody: RunStoredWorkflowTestsRequest,
  }): CancelablePromise<StoredWorkflowTestReport> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/stored/{name}/tests/run',
      path: {
        'slug': slug,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        422: `code: stored_workflow_invalid | validation_failed — the definition, revision, or request fields are invalid.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Evaluate scenario assertions and coverage on the server and issue a bound receipt.
   * @returns CheckStoredWorkflowPublicationResponse Server-issued publishing receipt and verified check metadata.
   * @throws ApiError
   */
  public static checkStoredWorkflowPublication({
    slug,
    name,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Saved stored workflow draft to check.
     */
    name: string,
    requestBody: CheckStoredWorkflowPublicationRequest,
  }): CancelablePromise<CheckStoredWorkflowPublicationResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/stored/{name}/publish-check',
      path: {
        'slug': slug,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        422: `code: stored_workflow_invalid | validation_failed — the definition, revision, or request fields are invalid.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Validate and publish the saved draft; taking over a YAML name requires explicit confirmation.
   * Published definitions survive future YAML deployments. A live default deployment is required. Runtime execution also requires workflows to be enabled on the platform. Events accepted before publication retain their captured definition.
   * @returns StoredWorkflowResponse publishStoredWorkflow result.
   * @throws ApiError
   */
  public static publishStoredWorkflow({
    slug,
    name,
    requestBody,
    environment,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow whose saved draft will be published.
     */
    name: string,
    requestBody: PublishStoredWorkflowRequest,
    /**
     * Project environment slug. Omitted or production is production. A stage's stored workflows are its own; it runs its manual and schedule workflows on its own deployment. A workflow is reached only through its own environment.
     */
    environment?: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<StoredWorkflowResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/stored/{name}/publish',
      path: {
        'slug': slug,
        'name': name,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      query: {
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        422: `code: stored_workflow_invalid | validation_failed — the definition, revision, or request fields are invalid.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Pause or resume automatic starts without cancelling existing runs.
   * @returns StoredWorkflowResponse setStoredWorkflowEnabled result.
   * @throws ApiError
   */
  public static setStoredWorkflowEnabled({
    slug,
    name,
    requestBody,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow whose automatic starts will be paused or resumed.
     */
    name: string,
    requestBody: SetStoredWorkflowEnabledRequest,
    /**
     * Project environment slug. Omitted or production is production. A stage's stored workflows are its own; it runs its manual and schedule workflows on its own deployment. A workflow is reached only through its own environment.
     */
    environment?: string,
  }): CancelablePromise<StoredWorkflowResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/workflows/stored/{name}/enabled',
      path: {
        'slug': slug,
        'name': name,
      },
      query: {
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        422: `code: stored_workflow_invalid | validation_failed — the definition, revision, or request fields are invalid.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Inspect scheduled workflow admission history
   * Started and skipped due minutes retained for 30 days. Requires app read access. History includes all linked tenants; optionally filter by tenant. No missed-minute catch-up is inferred.
   * @returns ListWorkflowScheduleOccurrencesResponse Newest nominal minutes first
   * @throws ApiError
   */
  public static listWorkflowScheduleOccurrences({
    slug,
    platformTenantId,
    cursor,
    limit = 100,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Only occurrences for this platform tenant within the app.
     */
    platformTenantId?: string,
    /**
     * next_cursor from the previous page. An expired cursor returns an empty page.
     */
    cursor?: string,
    /**
     * Maximum occurrences returned per page.
     */
    limit?: number,
  }): CancelablePromise<ListWorkflowScheduleOccurrencesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/schedules/occurrences',
      path: {
        'slug': slug,
      },
      query: {
        'platform_tenant_id': platformTenantId,
        'cursor': cursor,
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Preview selected skipped schedule occurrence replays
   * Read-only advisory check of up to 20 retained skipped occurrences against the current live deployment, workflow definition, tenant schedule settings, overlap state, and app quota. Replay rechecks every condition.
   * @returns WorkflowScheduleReplayResponse Preview outcomes in chronological order.
   * @throws ApiError
   */
  public static previewWorkflowScheduleReplays({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: WorkflowScheduleReplayRequest,
  }): CancelablePromise<WorkflowScheduleReplayResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/schedules/occurrences:replay-preview',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Replay selected skipped schedule occurrences
   * Starts at most 20 selected skipped occurrences in chronological order, using the same live deployment and matching workflow definition, and the ordinary app quota and overlap checks. Each occurrence can create at most one replay run; blocked items are returned with their outcome.
   * @returns WorkflowScheduleReplayResponse Replay outcomes in chronological order.
   * @throws ApiError
   */
  public static replayWorkflowScheduleOccurrences({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: WorkflowScheduleReplayRequest,
  }): CancelablePromise<WorkflowScheduleReplayResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/schedules/occurrences:replay',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Inspect deployed workflow schedules and their latest admission outcome.
   * Returns schedules from the default-scope live deployment, their next
   * nominal fire time and the most recent durable admission outcome.
   * When scheduling is unavailable, unavailable_reason explains why and
   * next_fire_at is omitted. Runtime availability reflects the API configuration;
   * operators must enable the same workflow gate on the scheduler.
   * Disabling or redeploying a schedule does not cancel existing runs.
   * No live default deployment returns an empty schedules array.
   *
   * @returns ListWorkflowSchedulesResponse Deployed schedules and runtime availability.
   * @throws ApiError
   */
  public static listWorkflowSchedules({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ListWorkflowSchedulesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/schedules',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `Caller lacks the required read scope.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Preview a deployed workflow schedule.
   * Read-only simulation of upcoming local fire times and the next catch-up decision using the durable cursor. Fire times follow Gregale daylight-saving rules. No run is admitted or cursor changed.
   * @returns WorkflowSchedulePreviewResponse Preview evaluated for this app's active deployment.
   * @throws ApiError
   */
  public static getWorkflowSchedulePreview({
    slug,
    name,
    at,
    since,
    count = 5,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Schedule workflow name from the effective live deployment.
     */
    name: string,
    /**
     * RFC3339 time for evaluating future fire times and catch-up; defaults to the current time and is limited to five years from now.
     */
    at?: string,
    /**
     * Simulated prior evaluation time, useful for reviewing missed-fire catch-up. Defaults to the durable cursor.
     */
    since?: string,
    /**
     * Maximum number of future local fire times to include.
     */
    count?: number,
  }): CancelablePromise<WorkflowSchedulePreviewResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/schedules/{name}/preview',
      path: {
        'slug': slug,
        'name': name,
      },
      query: {
        'at': at,
        'since': since,
        'count': count,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Start a durable workflow run.
   * Snapshots the named effective workflow definition from the app's live
   * default deployment and dashboard publications and creates a pending run. The optional request body is
   * retained as the workflow input and may be any valid JSON value. An
   * optional Idempotency-Key binds this request to its original run for as
   * long as that run is retained. A matching retry returns the original
   * run, including its original definition snapshot; reusing the key with
   * different input returns 409.
   *
   * @returns WorkflowRunResponse The new pending workflow run.
   * @throws ApiError
   */
  public static createWorkflowRun({
    slug,
    name,
    environment,
    idempotencyKey,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Workflow name from the app's effective published definitions.
     */
    name: string,
    /**
     * Project environment slug. Starts the run on that stage's live deployment with the stage's own stored workflows; omitted or production is production.
     */
    environment?: string,
    /**
     * Stable caller key for retrying this run creation. Reuse only with the same workflow input.
     */
    idempotencyKey?: string,
    requestBody?: any,
  }): CancelablePromise<WorkflowRunResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/{name}/runs',
      path: {
        'slug': slug,
        'name': name,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      query: {
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_workflows_not_allowed — this plan does not include durable workflows.`,
        403: `code: plan_workflows_quota | forbidden — the concurrent-run cap is exhausted or the caller lacks scope.`,
        404: `code: workflow_definition_not_found | app_not_found — the app or named live workflow definition does not exist.`,
        409: `Tenant-required apps need a tenant-scoped run route, or the Idempotency-Key was already used with different workflow input.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Find a retained workflow run by its original pipeline-tool start key.
   * Reads the existing workflow admission binding for this app and workflow.
   * A successful response contains only the native run ID. This operation
   * applies to non-tenant pipeline-tool starts while the run is retained.
   *
   * @returns WorkflowRunStartLookupResponse An accepted run for this key.
   * @throws ApiError
   */
  public static lookupWorkflowRunStart({
    slug,
    name,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Workflow name used for the original start.
     */
    name: string,
    /**
     * The pipeline tool start receipt's original native idempotency key.
     */
    idempotencyKey: string,
  }): CancelablePromise<WorkflowRunStartLookupResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/run-starts/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: workflow_run_not_found | app_not_found — no retained scoped start matches this key.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Start a durable workflow run for an account-owned tenant.
   * Account owners can start a run for a tenant linked to the app through an
   * active API consumer or active tenant surface. The tenant ID is persisted
   * and propagated through trusted internal step dispatch metadata. Managed
   * operation steps may deliver effects only to an explicitly subscribed
   * receiver owned by that same tenant. Outbound steps can use an existing
   * app-bound customer-managed integration; the signed run identity and
   * active tenant-to-app link are checked at dispatch and outbound
   * authorization. Integration credentials and route policies remain
   * app-scoped and shared across tenants. Tenant-bound runs can wait for
   * externally supplied events and callbacks through the authenticated
   * tenant-self continuation routes. Schedule-triggered workflows on tenant-required apps
   * are admitted once per active linked tenant from the live default publication.
   *
   * @returns WorkflowRunResponse The new pending tenant-scoped workflow run.
   * @throws ApiError
   */
  public static createTenantWorkflowRun({
    tenantId,
    slug,
    name,
    requestBody,
  }: {
    /**
     * Customer record to bind to the new workflow execution.
     */
    tenantId: string,
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Name of the published workflow definition to run.
     */
    name: string,
    requestBody?: any,
  }): CancelablePromise<WorkflowRunResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/{tenant_id}/apps/{slug}/workflows/{name}/runs',
      path: {
        'tenant_id': tenantId,
        'slug': slug,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `The account plan does not include tenant-scoped durable workflow runs.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The app is not configured to accept tenant-scoped workflow runs.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Start a durable workflow run as the authenticated platform tenant.
   * Uses the tenant ID from the authenticated platform tenant access token.
   * The tenant must be actively linked to the app. Requires the
   * platform_tenant:invocations:manage scope. Managed operation effects are
   * delivered only to an explicitly subscribed receiver owned by this
   * tenant. Outbound steps can use an existing app-bound customer-managed
   * integration; the signed run identity and active tenant-to-app link are
   * checked at dispatch and outbound authorization. Integration credentials
   * and route policies remain app-scoped and shared across tenants. This
   * tenant-self API also supports authenticated event waits and callbacks.
   * Schedule-triggered workflows are admitted independently for each active
   * tenant link. The published cadence is the default; triggers marked
   * tenant_configurable can be overridden through the tenant-self schedule
   * API without changing workflow input or steps.
   *
   * @returns WorkflowRunResponse A pending workflow run created with the authenticated tenant identity.
   * @throws ApiError
   */
  public static createPlatformTenantSelfWorkflowRun({
    slug,
    name,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Identifier of the workflow definition to start for this tenant.
     */
    name: string,
    requestBody?: any,
  }): CancelablePromise<WorkflowRunResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/platform-tenant-self/apps/{slug}/workflows/{name}/runs',
      path: {
        'slug': slug,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The app does not accept workflow runs for this authenticated tenant identity.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * List durable workflow runs for the authenticated tenant in an app.
   * Requires platform_tenant:invocations:read. The tenant must be actively
   * linked to the app. Results are filtered by the authenticated tenant in
   * storage, include only that tenant's runs, and use the same filters and
   * offset pagination as the account-owned app run history endpoint.
   * Foreign or unbound apps return 404.
   *
   * @returns ListWorkflowRunsResponse A page of workflow runs owned by the authenticated tenant.
   * @throws ApiError
   */
  public static listPlatformTenantSelfWorkflowRuns({
    slug,
    status,
    workflowName,
    createdAfter,
    createdBefore,
    limit = 50,
    offset,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Return only runs in this lifecycle state.
     */
    status?: 'pending' | 'running' | 'awaiting_event' | 'succeeded' | 'failed' | 'dead',
    /**
     * Restrict results to one workflow name.
     */
    workflowName?: string,
    /**
     * Keep runs created at or after this RFC3339 timestamp.
     */
    createdAfter?: string,
    /**
     * Keep runs created at or before this RFC3339 timestamp.
     */
    createdBefore?: string,
    /**
     * Maximum tenant-owned runs to include in this response.
     */
    limit?: number,
    /**
     * Number of matching tenant-owned runs to skip.
     */
    offset?: number,
  }): CancelablePromise<ListWorkflowRunsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/platform-tenant-self/apps/{slug}/workflows/runs',
      path: {
        'slug': slug,
      },
      query: {
        'status': status,
        'workflow_name': workflowName,
        'created_after': createdAfter,
        'created_before': createdBefore,
        'limit': limit,
        'offset': offset,
      },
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
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Read this tenant's workflow run status and result.
   * Requires a tenant-bound token with platform_tenant:invocations:read. Foreign, unbound, and missing runs return the same 404.
   * @returns WorkflowRunResponse Workflow status and result for the authenticated tenant.
   * @throws ApiError
   */
  public static getPlatformTenantSelfWorkflowRun({
    id,
  }: {
    /**
     * Tenant-owned workflow run returned when starting the workflow.
     */
    id: string,
  }): CancelablePromise<WorkflowRunResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/platform-tenant-self/workflows/runs/{id}',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: workflow_run_not_found — the run is absent or outside the caller's workflow access.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * List callback handles for this tenant's workflow run.
   * Requires platform_tenant:invocations:read. Callback IDs identify waits but are not bearer credentials. Foreign, unbound, inactive-link, and missing runs return the same 404.
   * @returns ListWorkflowCallbacksResponse The run's declared callback waits and their handles.
   * @throws ApiError
   */
  public static listPlatformTenantSelfWorkflowCallbacks({
    id,
  }: {
    /**
     * Run whose callback waits are visible to the authenticated tenant.
     */
    id: string,
  }): CancelablePromise<ListWorkflowCallbacksResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/platform-tenant-self/workflows/runs/{id}/callbacks',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: workflow_run_not_found — the run is absent or outside the caller's workflow access.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Complete a callback wait for this tenant's workflow run.
   * Requires platform_tenant:invocations:manage. The callback ID is not a
   * credential; the authenticated tenant identity and active tenant-to-app
   * link are checked at the durable write. An identical retry returns
   * duplicate=true, including after the run finishes; a different payload
   * conflicts. Completion may arrive before the step parks and will be
   * consumed when the step becomes runnable. Foreign, unbound, inactive-link,
   * and missing runs return the same 404.
   *
   * @returns CompleteWorkflowCallbackResponse Receipt for a new callback value or an identical retry.
   * @throws ApiError
   */
  public static completePlatformTenantSelfWorkflowCallback({
    id,
    callbackId,
    requestBody,
  }: {
    /**
     * Tenant-owned run receiving this callback.
     */
    id: string,
    /**
     * UUID handle for the declared callback wait in this run.
     */
    callbackId: string,
    requestBody?: any,
  }): CancelablePromise<CompleteWorkflowCallbackResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/platform-tenant-self/workflows/runs/{id}/callbacks/{callback_id}',
      path: {
        'id': id,
        'callback_id': callbackId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: workflow_run_not_found | workflow_step_not_found — the tenant cannot access the run or its callback handle is not declared.`,
        409: `The wait is closed or this handle already contains a different JSON value.`,
        410: `The configured callback wait timeout has elapsed.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Deliver an external event to this tenant's waiting workflow run.
   * Requires platform_tenant:invocations:manage. The authenticated tenant identity and active tenant-to-app link are checked at the durable write. Foreign, unbound, inactive-link, and missing runs return the same 404. A matching retained event may be retried after the run finishes; reusing its key with different content conflicts.
   * @returns InjectWorkflowEventResponse The run accepted the event for processing.
   * @throws ApiError
   */
  public static injectPlatformTenantSelfWorkflowEvent({
    id,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Tenant-owned run receiving the event.
     */
    id: string,
    requestBody: InjectWorkflowEventRequest,
    /**
     * Preserve this key and event content when retrying a retained tenant workflow event.
     */
    idempotencyKey?: string,
  }): CancelablePromise<InjectWorkflowEventResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/platform-tenant-self/workflows/runs/{id}/events',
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
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: workflow_run_not_found — the run is absent or outside the caller's workflow access.`,
        409: `code: workflow_not_running for a new event on an inactive tenant run, or conflict when a retained event key has different content.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Cancel this tenant's active workflow run.
   * Requires a tenant-bound token with platform_tenant:invocations:manage. Repeating the request on a terminal run returns its current state.
   * @returns WorkflowRunResponse Workflow status after the cancellation request.
   * @throws ApiError
   */
  public static cancelPlatformTenantSelfWorkflowRun({
    id,
  }: {
    /**
     * Tenant-owned workflow run to cancel.
     */
    id: string,
  }): CancelablePromise<WorkflowRunResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/platform-tenant-self/workflows/runs/{id}/cancel',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: workflow_run_not_found — the run is absent or outside the caller's workflow access.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Inspect this tenant's workflow run and preview its safe continuation.
   * Requires a tenant-bound token with platform_tenant:invocations:read.
   * Foreign, unbound and missing runs return the same 404.
   * Returns a consistent read-only snapshot with queue reason, step states,
   * code identity and the existing resume planner. No actions, admission
   * reservations or audit mutations occur. Capacity and resume generation
   * are checked again by POST resume. Inputs, outputs, error text, tenant
   * identities and credentials are omitted. Responses use Cache-Control: no-store.
   *
   * @returns WorkflowRunDiagnosticsResponse Diagnostics and continuation blockers for the authenticated tenant's run.
   * @throws ApiError
   */
  public static getPlatformTenantSelfWorkflowRunDiagnostics({
    id,
  }: {
    /**
     * Workflow-run identifier restricted to the authenticated tenant.
     */
    id: string,
  }): CancelablePromise<WorkflowRunDiagnosticsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/platform-tenant-self/workflows/runs/{id}/diagnostics',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: workflow_run_not_found — the run is absent or outside the caller's workflow access.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Resume eligible failed actions in this tenant's workflow run.
   * Requires a tenant-bound token with platform_tenant:invocations:manage.
   * Send the current resume_count. The platform preserves completed work and
   * only reopens actions accepted by the workflow's safe-resume rules.
   * Foreign, unbound, and missing runs return the same 404.
   *
   * @returns WorkflowRunResponse The queued run with its incremented resume_count.
   * @throws ApiError
   */
  public static resumePlatformTenantSelfWorkflowRun({
    id,
    requestBody,
  }: {
    /**
     * Failed or dead workflow run owned by the authenticated tenant.
     */
    id: string,
    requestBody: ResumeWorkflowRunRequest,
  }): CancelablePromise<WorkflowRunResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/platform-tenant-self/workflows/runs/{id}/resume',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `The account plan does not include durable workflows.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: workflow_run_not_found — the run is absent or outside the caller's workflow access.`,
        409: `The run is stale, unsafe to resume, or has reached its resume limit.`,
        413: `Resume requests are limited to 4096 bytes.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * List durable workflow runs for an app.
   * @returns ListWorkflowRunsResponse A page of workflow runs.
   * @throws ApiError
   */
  public static listWorkflowRuns({
    slug,
    status,
    workflowName,
    createdAfter,
    createdBefore,
    limit = 50,
    offset,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Optional exact status filter.
     */
    status?: 'pending' | 'running' | 'awaiting_event' | 'succeeded' | 'failed' | 'dead',
    /**
     * Optional exact workflow name filter.
     */
    workflowName?: string,
    /**
     * Include runs created at or after this RFC3339 timestamp.
     */
    createdAfter?: string,
    /**
     * Include runs created at or before this RFC3339 timestamp.
     */
    createdBefore?: string,
    /**
     * Maximum runs to return in this page.
     */
    limit?: number,
    /**
     * Number of runs to skip before returning results.
     */
    offset?: number,
  }): CancelablePromise<ListWorkflowRunsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/runs',
      path: {
        'slug': slug,
      },
      query: {
        'status': status,
        'workflow_name': workflowName,
        'created_after': createdAfter,
        'created_before': createdBefore,
        'limit': limit,
        'offset': offset,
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
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Preview cancellation eligibility for selected queued workflow runs.
   * Classifies up to 20 selected runs without changing them. A run is
   * eligible only while it is pending and has never started. This is an
   * advisory snapshot; the cancellation action rechecks eligibility while
   * holding the same run lock used by dispatch claims. Runs outside the app
   * are reported as not_found.
   *
   * @returns WorkflowQueuedRunCancelResponse One preview classification per selected run, in request order.
   * @throws ApiError
   */
  public static previewUnstartedWorkflowRunCancellations({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: WorkflowQueuedRunCancelRequest,
  }): CancelablePromise<WorkflowQueuedRunCancelResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/runs:cancel-preview',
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
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Cancel selected queued workflow runs that have never started.
   * Atomically rechecks and cancels the selected runs that remain pending
   * and have no started_at timestamp. A run claimed after preview is
   * reported as already_started or not_queued and is left alone. Started
   * runs and retries are never cancelled by this bulk action. Eligible
   * runs transition to failed with cancelled_at set. The bounded batch is
   * committed as one transaction.
   *
   * @returns WorkflowQueuedRunCancelResponse One final outcome per selected run, in request order.
   * @throws ApiError
   */
  public static cancelUnstartedWorkflowRuns({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: WorkflowQueuedRunCancelRequest,
  }): CancelablePromise<WorkflowQueuedRunCancelResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/runs:cancel-queued',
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
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Get a durable workflow run.
   * @returns WorkflowRunResponse The workflow run.
   * @throws ApiError
   */
  public static getWorkflowRun({
    id,
  }: {
    /**
     * Workflow-run identifier to retrieve.
     */
    id: string,
  }): CancelablePromise<WorkflowRunResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/workflows/runs/{id}',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: workflow_run_not_found — the run is absent or outside the caller's workflow access.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * List the step attempts for a workflow run.
   * @returns ListWorkflowStepsResponse Ordered workflow step attempts.
   * @throws ApiError
   */
  public static listWorkflowSteps({
    id,
  }: {
    /**
     * Workflow-run identifier whose step attempts are returned.
     */
    id: string,
  }): CancelablePromise<ListWorkflowStepsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/workflows/runs/{id}/steps',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: workflow_run_not_found — the run is absent or outside the caller's workflow access.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * List executor attempts for one workflow step.
   * @returns ListWorkflowStepAttemptsResponse Ordered executor attempts, including retry and condition-check outcomes.
   * @throws ApiError
   */
  public static listWorkflowStepAttempts({
    id,
    step,
  }: {
    /**
     * Parent run for the requested executor-attempt history.
     */
    id: string,
    /**
     * Workflow step name whose executor attempts are returned.
     */
    step: string,
  }): CancelablePromise<ListWorkflowStepAttemptsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/workflows/runs/{id}/steps/{step}/attempts',
      path: {
        'id': id,
        'step': step,
      },
      errors: {
        401: `code: unauthorized`,
        404: `The workflow run is absent or not owned by the caller, or code: workflow_step_not_found — the requested step is absent.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Retry one failed or dead HTTP step in its existing workflow run.
   * Requeues the same run and preserves the failed step's persisted input
   * and attempt history. Only terminal failed or dead HTTP steps are eligible. The
   * request conflicts if another step is active, failed, or dead, a downstream
   * step already succeeded, or the run was cancelled. Skipped dependent
   * steps are reopened so ordinary DAG evaluation can continue. Each manual
   * retry grants one new dispatch and does not reset the manifest's
   * automatic retry budget.
   *
   * @returns WorkflowRunResponse The workflow run has been requeued at the requested step.
   * @throws ApiError
   */
  public static retryWorkflowStep({
    id,
    step,
  }: {
    /**
     * Workflow run whose failed step should be retried.
     */
    id: string,
    /**
     * Failed HTTP step to resume in the existing run.
     */
    step: string,
  }): CancelablePromise<WorkflowRunResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/workflows/runs/{id}/steps/{step}/retry',
      path: {
        'id': id,
        'step': step,
      },
      errors: {
        401: `code: unauthorized`,
        402: `The account plan does not include workflows.`,
        403: `The account has reached its concurrent workflow run limit.`,
        404: `code: workflow_run_not_found — the run is absent or outside the caller's workflow access.`,
        409: `The run or step is not in a state that can be safely retried.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * List callback handles for a workflow run.
   * Callback IDs identify waits but are not bearer credentials; completion requires authorization for the run owner.
   * @returns ListWorkflowCallbacksResponse Callback handles from the run's snapshotted definition.
   * @throws ApiError
   */
  public static listWorkflowCallbacks({
    id,
  }: {
    /**
     * Workflow-run identifier.
     */
    id: string,
  }): CancelablePromise<ListWorkflowCallbacksResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/workflows/runs/{id}/callbacks',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: workflow_run_not_found — the run is absent or outside the caller's workflow access.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Complete one callback wait.
   * Requires the run owner's workflow-write authorization. An identical
   * retry returns duplicate=true, including after the run finishes; a
   * different payload conflicts. Completion may arrive before the step
   * parks and will be consumed when the step becomes runnable.
   *
   * @returns CompleteWorkflowCallbackResponse The callback was durably received or was an identical retry.
   * @throws ApiError
   */
  public static completeWorkflowCallback({
    id,
    callbackId,
    requestBody,
  }: {
    /**
     * Workflow run whose callback will be completed.
     */
    id: string,
    /**
     * Stable callback handle returned by the callback list endpoint.
     */
    callbackId: string,
    requestBody?: any,
  }): CancelablePromise<CompleteWorkflowCallbackResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/workflows/runs/{id}/callbacks/{callback_id}',
      path: {
        'id': id,
        'callback_id': callbackId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: workflow_run_not_found | workflow_step_not_found — the caller does not own the run or its callback handle is not declared.`,
        409: `Callback is closed or the ID was completed with different JSON.`,
        410: `Callback wait has expired.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Bind one verified Stripe object event to a workflow callback.
   * Requires account workflow-write authorization and a Stripe inbound
   * webhook endpoint owned by the same app. Repeating the identical
   * binding is safe; another callback cannot claim the same endpoint,
   * event type, and object ID. The endpoint's existing URL and signing
   * secret are reused.
   *
   * @returns WorkflowCallbackWebhookBindingResponse The durable binding, whether newly created or already present.
   * @throws ApiError
   */
  public static putWorkflowCallbackWebhookBinding({
    id,
    callbackId,
    requestBody,
  }: {
    /**
     * Workflow run that owns the callback binding.
     */
    id: string,
    /**
     * Stable callback handle to bind to one verified provider event.
     */
    callbackId: string,
    requestBody: CreateWorkflowCallbackWebhookBindingRequest,
  }): CancelablePromise<WorkflowCallbackWebhookBindingResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/workflows/runs/{id}/callbacks/{callback_id}/webhook-binding',
      path: {
        'id': id,
        'callback_id': callbackId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: workflow_run_not_found — the run is absent or outside the caller's workflow access.`,
        409: `The callback is closed, or the callback/provider event already has a different binding.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Read the callback's verified webhook binding.
   * @returns WorkflowCallbackWebhookBindingResponse The bound provider event. No endpoint URL or secret is returned.
   * @throws ApiError
   */
  public static getWorkflowCallbackWebhookBinding({
    id,
    callbackId,
  }: {
    /**
     * Workflow run that owns the callback binding.
     */
    id: string,
    /**
     * Stable callback handle to bind to one verified provider event.
     */
    callbackId: string,
  }): CancelablePromise<WorkflowCallbackWebhookBindingResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/workflows/runs/{id}/callbacks/{callback_id}/webhook-binding',
      path: {
        'id': id,
        'callback_id': callbackId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: workflow_run_not_found — the run is absent or outside the caller's workflow access.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Stop routing the provider event to this callback.
   * Later verified provider events resume ordinary app delivery; an already verified in-flight request may still complete the callback.
   * @returns void
   * @throws ApiError
   */
  public static deleteWorkflowCallbackWebhookBinding({
    id,
    callbackId,
  }: {
    /**
     * Workflow run that owns the callback binding.
     */
    id: string,
    /**
     * Stable callback handle to bind to one verified provider event.
     */
    callbackId: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/workflows/runs/{id}/callbacks/{callback_id}/webhook-binding',
      path: {
        'id': id,
        'callback_id': callbackId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: workflow_run_not_found — the run is absent or outside the caller's workflow access.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Deliver an external event to a waiting workflow run.
   * A matching retained event may be retried after the run finishes. Reusing an event key with different content conflicts.
   * @returns InjectWorkflowEventResponse The event was recorded.
   * @throws ApiError
   */
  public static injectWorkflowEvent({
    id,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Workflow-run identifier that receives the event.
     */
    id: string,
    requestBody: InjectWorkflowEventRequest,
    /**
     * Reuse the same key and event content to retry while the event is retained.
     */
    idempotencyKey?: string,
  }): CancelablePromise<InjectWorkflowEventResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/workflows/runs/{id}/events',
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
        404: `code: workflow_run_not_found — the run is absent or outside the caller's workflow access.`,
        409: `code: workflow_not_running for a new event on an inactive run, or conflict when a retained event key has different content.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Inspect a workflow run and preview its safe continuation.
   * Requires the normal account read scope and MFA.
   * Returns a consistent read-only snapshot with queue reason, step states,
   * code identity and the existing resume planner. No actions, admission
   * reservations or audit mutations occur. Capacity and resume generation
   * are checked again by POST resume. Inputs, outputs, error text, tenant
   * identities and credentials are omitted. Responses use Cache-Control: no-store.
   *
   * @returns WorkflowRunDiagnosticsResponse Current diagnostics and an advisory resume preview, including blockers for ineligible runs.
   * @throws ApiError
   */
  public static getWorkflowRunDiagnostics({
    id,
  }: {
    /**
     * Durable workflow-run identifier.
     */
    id: string,
  }): CancelablePromise<WorkflowRunDiagnosticsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/workflows/runs/{id}/diagnostics',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: workflow_run_not_found — the run is absent or outside the caller's workflow access.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Resume eligible failed actions in a durable workflow run.
   * Reopens eligible failed actions with a fresh retry budget while preserving
   * the original definition, inputs, successful steps, batch results, guard
   * decisions, action idempotency keys and attempt history. Requires the
   * current resume_count and honors Idempotency-Key for request replay.
   * Cancelled runs, active calls or waits, executed failure/timeout handlers,
   * failed control steps and replay-unsafe integration mutations are rejected.
   * A live default deployment and valid integration bindings are required.
   * Each run permits at most 16 resumptions and counts against active-run quotas.
   *
   * @returns WorkflowRunResponse The queued workflow run with its incremented resume_count.
   * @throws ApiError
   */
  public static resumeWorkflowRun({
    id,
    requestBody,
  }: {
    /**
     * Failed or dead workflow-run identifier to resume.
     */
    id: string,
    requestBody: ResumeWorkflowRunRequest,
  }): CancelablePromise<WorkflowRunResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/workflows/runs/{id}/resume',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_workflows_not_allowed — this plan does not include workflows.`,
        403: `code: plan_workflows_quota | forbidden — active-run quota exhausted or required scope missing.`,
        404: `code: workflow_run_not_found — the run is absent or outside the caller's workflow access.`,
        409: `code: workflow_resume_conflict, workflow_resume_unsafe, or workflow_resume_limit.`,
        413: `code: request_body_too_large — resume requests are limited to 4096 bytes.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * List the recorded resumptions of a workflow run.
   * @returns ListWorkflowResumesResponse Resume history in increasing resume_number order, bounded to 16 records.
   * @throws ApiError
   */
  public static listWorkflowResumes({
    id,
  }: {
    /**
     * Workflow-run identifier whose continuation history is requested.
     */
    id: string,
  }): CancelablePromise<ListWorkflowResumesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/workflows/runs/{id}/resumes',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: workflow_run_not_found — the run is absent or outside the caller's workflow access.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Cancel a durable workflow run.
   * Marks a non-terminal run failed with an operator-cancelled error and
   * skips its pending, running, and waiting steps. Repeating the request on
   * a terminal run returns the existing run.
   *
   * @returns WorkflowRunResponse The terminal workflow run.
   * @throws ApiError
   */
  public static cancelWorkflowRun({
    id,
  }: {
    /**
     * Workflow-run identifier to cancel.
     */
    id: string,
  }): CancelablePromise<WorkflowRunResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/workflows/runs/{id}/cancel',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: workflow_run_not_found — the run is absent or outside the caller's workflow access.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * List production code workflows that support agent sessions.
   * Includes declared session agents and those verified on the current deployment.
   * @returns any Available session workflow names.
   * @throws ApiError
   */
  public static discoverWorkflowSessionAgents({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<{
    items: Array<string>;
  }> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/session-agents',
      path: {
        'slug': slug,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
   * Search session history by user message or session ID, newest first.
   * @returns any Scoped session summaries and an optional cursor.
   * @throws ApiError
   */
  public static listWorkflowAgentSessions({
    slug,
    name,
    q,
    after,
    limit = 20,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Name of the code workflow that runs the session agent.
     */
    name: string,
    /**
     * Literal search of up to 128 UTF-8 bytes.
     */
    q?: string,
    /**
     * Return sessions older than this session ID (the previous page's next value).
     */
    after?: string,
    /**
     * Sessions per page.
     */
    limit?: number,
  }): CancelablePromise<{
    next?: string;
    items: Array<WorkflowAgentSessionSummary>;
  }> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/{name}/agent-sessions',
      path: {
        'slug': slug,
        'name': name,
      },
      query: {
        'q': q,
        'after': after,
        'limit': limit,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
   * Create a persistent session for a code workflow.
   * Requires agent access and a production app without platform tenants. Requires deploy write scope.
   * @returns WorkflowAgentSession The session and its messages.
   * @throws ApiError
   */
  public static createWorkflowAgentSession({
    slug,
    name,
    idempotencyKey,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Name of the code workflow that runs the session agent.
     */
    name: string,
    /**
     * 1 to 128 bytes. A retry with the same key and input returns the first result.
     */
    idempotencyKey: string,
    requestBody: WorkflowAgentSessionOptions,
  }): CancelablePromise<WorkflowAgentSession> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/{name}/agent-sessions',
      path: {
        'slug': slug,
        'name': name,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
   * Read the conversation and cumulative usage.
   * Requires agent access and a production app without platform tenants. Requires read scope.
   * @returns WorkflowAgentSession The session's turns, budget and usage.
   * @throws ApiError
   */
  public static getWorkflowAgentSession({
    slug,
    name,
    session,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Name of the code workflow that runs the session agent.
     */
    name: string,
    /**
     * Agent session ID.
     */
    session: string,
  }): CancelablePromise<WorkflowAgentSession> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/{name}/agent-sessions/{session}',
      path: {
        'slug': slug,
        'name': name,
        'session': session,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
   * Close a session after its last run finishes.
   * Fails with 409 while a run is active; closed sessions keep their history until cleanup. Requires agent access, a production app without platform tenants and deploy write scope.
   * @returns WorkflowAgentSession The closed session and its messages.
   * @throws ApiError
   */
  public static closeWorkflowAgentSession({
    slug,
    name,
    session,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Name of the code workflow that runs the session agent.
     */
    name: string,
    /**
     * Agent session ID.
     */
    session: string,
  }): CancelablePromise<WorkflowAgentSession> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/workflows/{name}/agent-sessions/{session}',
      path: {
        'slug': slug,
        'name': name,
        'session': session,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
   * Admit one message as an independent workflow run.
   * Each message runs as its own workflow; a retry with the same Idempotency-Key returns the recorded turn. Requires agent access, a production app without platform tenants and deploy write scope.
   * @returns WorkflowAgentTurn The accepted or replayed turn. Poll the session to read the completed result.
   * @throws ApiError
   */
  public static sendWorkflowAgentMessage({
    slug,
    name,
    session,
    idempotencyKey,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Name of the code workflow that runs the session agent.
     */
    name: string,
    /**
     * Agent session ID.
     */
    session: string,
    /**
     * 1 to 128 bytes. A retry with the same key and input returns the first result.
     */
    idempotencyKey: string,
    requestBody: {
      /**
       * Maximum 4096 UTF-8 bytes.
       */
      message: string;
    },
  }): CancelablePromise<WorkflowAgentTurn> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/messages',
      path: {
        'slug': slug,
        'name': name,
        'session': session,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
   * Publish assistant text from the active model step.
   * The session workflow SDK opens one duplex request per model invocation.
   * Requires deploy write access and streaming enabled on this session workflow.
   * Send one JSON header with the driver invocation and step name, followed
   * by newline-delimited JSON strings of visible text, up to 16384 UTF-8 bytes.
   * Response events report ready, alive, saved or cancelled. The session
   * event stream serves the text to subscribers.
   *
   * @returns string Model stream accepted.
   * @throws ApiError
   */
  public static publishWorkflowAgentModelText({
    slug,
    name,
    session,
    run,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Name of the code workflow that runs the session agent.
     */
    name: string,
    /**
     * Agent session ID.
     */
    session: string,
    /**
     * Workflow run ID of one session turn.
     */
    run: string,
    requestBody: string,
  }): CancelablePromise<string> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/model-stream',
      path: {
        'slug': slug,
        'name': name,
        'session': session,
        'run': run,
      },
      body: requestBody,
      mediaType: 'application/x-ndjson',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
   * Replay and follow session progress and optional assistant text.
   * Requires agent access and read scope for the production app.
   * The cursor is exclusive. Last-Event-ID takes precedence over after.
   * Clear the previous draft on message.started, append message.delta text
   * and replace the draft with message.completed text on success.
   *
   * @returns string Result for the specified session run.
   * @throws ApiError
   */
  public static streamWorkflowAgentEvents({
    slug,
    name,
    session,
    run,
    lastEventId,
    after,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Name of the code workflow that runs the session agent.
     */
    name: string,
    /**
     * Agent session ID.
     */
    session: string,
    /**
     * Workflow run ID of one session turn.
     */
    run: string,
    /**
     * Resume after this event ID; EventSource sends it on reconnect.
     */
    lastEventId?: number,
    /**
     * Resume after this event ID when the client cannot set Last-Event-ID.
     */
    after?: number,
  }): CancelablePromise<string> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/events',
      path: {
        'slug': slug,
        'name': name,
        'session': session,
        'run': run,
      },
      headers: {
        'Last-Event-ID': lastEventId,
      },
      query: {
        'after': after,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
   * Inspect a pending approval and its input.
   * Requires agent access and deploy write scope for the production app.
   * @returns any The approval request, its input and decision state.
   * @throws ApiError
   */
  public static getWorkflowAgentApproval({
    slug,
    name,
    session,
    run,
    approval,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Name of the code workflow that runs the session agent.
     */
    name: string,
    /**
     * Agent session ID.
     */
    session: string,
    /**
     * Workflow run ID of one session turn.
     */
    run: string,
    /**
     * The wait name after the run ID and colon in approvalId.
     */
    approval: string,
  }): CancelablePromise<{
    approvalId: string;
    runId: string;
    tool: string;
    input: any;
  }> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/approvals/{approval}',
      path: {
        'slug': slug,
        'name': name,
        'session': session,
        'run': run,
        'approval': approval,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
   * Approve or reject a pending tool call.
   * A decision is final; a second decision returns 409. Requires agent access and deploy write scope for the production app.
   * @returns any The recorded decision.
   * @throws ApiError
   */
  public static decideWorkflowAgentApproval({
    slug,
    name,
    session,
    run,
    approval,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Name of the code workflow that runs the session agent.
     */
    name: string,
    /**
     * Agent session ID.
     */
    session: string,
    /**
     * Workflow run ID of one session turn.
     */
    run: string,
    /**
     * The wait name after the run ID and colon in approvalId.
     */
    approval: string,
    requestBody: {
      approved: boolean;
      /**
       * Shown to the agent with a rejection, at most 1024 UTF-8 bytes.
       */
      reason?: string;
    },
  }): CancelablePromise<{
    approvalId: string;
    approved: boolean;
  }> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/approvals/{approval}',
      path: {
        'slug': slug,
        'name': name,
        'session': session,
        'run': run,
        'approval': approval,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
   * Cancel a workflow belonging to this session.
   * Cancels only this session's latest turn. Requires agent access and deploy write scope for the production app.
   * @returns WorkflowAgentTurn The turn after the cancellation request.
   * @throws ApiError
   */
  public static cancelWorkflowAgentTurn({
    slug,
    name,
    session,
    run,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Name of the code workflow that runs the session agent.
     */
    name: string,
    /**
     * Agent session ID.
     */
    session: string,
    /**
     * Workflow run ID of one session turn.
     */
    run: string,
  }): CancelablePromise<WorkflowAgentTurn> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/cancel',
      path: {
        'slug': slug,
        'name': name,
        'session': session,
        'run': run,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
   * Submit the last failed or cancelled message as a separate run.
   * Only the latest failed or cancelled turn can be retried. Requires agent access and deploy write scope for the production app.
   * @returns WorkflowAgentTurn The newly admitted or replayed turn.
   * @throws ApiError
   */
  public static retryWorkflowAgentTurn({
    slug,
    name,
    session,
    run,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Name of the code workflow that runs the session agent.
     */
    name: string,
    /**
     * Agent session ID.
     */
    session: string,
    /**
     * Workflow run ID of one session turn.
     */
    run: string,
    /**
     * 1 to 128 bytes. A retry with the same key and input returns the first result.
     */
    idempotencyKey: string,
  }): CancelablePromise<WorkflowAgentTurn> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/retry',
      path: {
        'slug': slug,
        'name': name,
        'session': session,
        'run': run,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
   * Read an opt-in workspace patch bounded by the output policy.
   * Available only when the session workflow saves patches. Requires agent access and deploy write scope for the production app.
   * @returns any The bounded patch and whether it was truncated.
   * @throws ApiError
   */
  public static getWorkflowAgentPatch({
    slug,
    name,
    session,
    run,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Name of the code workflow that runs the session agent.
     */
    name: string,
    /**
     * Agent session ID.
     */
    session: string,
    /**
     * Workflow run ID of one session turn.
     */
    run: string,
  }): CancelablePromise<{
    patch: string;
    truncated: boolean;
  }> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/patch',
      path: {
        'slug': slug,
        'name': name,
        'session': session,
        'run': run,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
   * List hosted agents by name.
   * @returns HostedAgentList Agents without their version settings.
   * @throws ApiError
   */
  public static listHostedAgents({
    after,
    limit = 50,
  }: {
    /**
     * Return agents after this name.
     */
    after?: string,
    /**
     * Items to return in one page.
     */
    limit?: number,
  }): CancelablePromise<HostedAgentList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agents',
      query: {
        'after': after,
        'limit': limit,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
   * Create a hosted agent and its first version.
   * @returns HostedAgent The agent that was created.
   * @throws ApiError
   */
  public static createHostedAgent({
    requestBody,
    idempotencyKey,
  }: {
    /**
     * The agent and its first version.
     */
    requestBody: CreateHostedAgentRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<HostedAgent> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/agents',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Read a hosted agent and its latest version.
   * @returns HostedAgent The agent with its version settings.
   * @throws ApiError
   */
  public static getHostedAgent({
    agent,
  }: {
    /**
     * The hosted agent name.
     */
    agent: string,
  }): CancelablePromise<HostedAgent> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agents/{agent}',
      path: {
        'agent': agent,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
   * Delete a hosted agent.
   * @returns void
   * @throws ApiError
   */
  public static deleteHostedAgent({
    agent,
  }: {
    /**
     * The hosted agent name.
     */
    agent: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/agents/{agent}',
      path: {
        'agent': agent,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
   * Publish a new version of a hosted agent.
   * Agents managed by an app change only when the app deploys.
   * @returns HostedAgentVersion The version that was published.
   * @throws ApiError
   */
  public static createHostedAgentVersion({
    agent,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * The hosted agent name.
     */
    agent: string,
    /**
     * The complete settings of the version.
     */
    requestBody: HostedAgentVersionSpec,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<HostedAgentVersion> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/agents/{agent}/versions',
      path: {
        'agent': agent,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Read one version of a hosted agent.
   * @returns HostedAgentVersion The version and its settings.
   * @throws ApiError
   */
  public static getHostedAgentVersion({
    agent,
    version,
  }: {
    /**
     * The hosted agent name.
     */
    agent: string,
    /**
     * The hosted agent version to read.
     */
    version: number,
  }): CancelablePromise<HostedAgentVersion> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agents/{agent}/versions/{version}',
      path: {
        'agent': agent,
        'version': version,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
   * Start a run of a hosted agent.
   * A dedupe key that matches an earlier run returns that run.
   * @returns HostedAgentRun The earlier run with this dedupe key.
   * @throws ApiError
   */
  public static createHostedAgentRun({
    agent,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * The hosted agent name.
     */
    agent: string,
    /**
     * What the run works on.
     */
    requestBody: CreateHostedAgentRunRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<HostedAgentRun> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/agents/{agent}/runs',
      path: {
        'agent': agent,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Read how finished runs of a hosted agent went.
   * @returns HostedAgentStats Success, speed and spend by version, and tool failures.
   * @throws ApiError
   */
  public static getHostedAgentStats({
    agent,
    days = 7,
  }: {
    /**
     * The hosted agent name.
     */
    agent: string,
    /**
     * How many days to cover.
     */
    days?: number,
  }): CancelablePromise<HostedAgentStats> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agents/{agent}/stats',
      path: {
        'agent': agent,
      },
      query: {
        'days': days,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
   * Group failed runs of a hosted agent by cause.
   * @returns HostedAgentRunFailures The groups of failed runs.
   * @throws ApiError
   */
  public static listHostedAgentFailures({
    agent,
    days = 7,
  }: {
    /**
     * The hosted agent name.
     */
    agent: string,
    /**
     * How many days of runs to read.
     */
    days?: number,
  }): CancelablePromise<HostedAgentRunFailures> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agents/{agent}/failures',
      path: {
        'agent': agent,
      },
      query: {
        'days': days,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
   * List what a hosted agent remembers.
   * @returns HostedAgentRunMemoryList Facts and the position of the next page.
   * @throws ApiError
   */
  public static listHostedAgentMemories({
    agent,
    tenant,
    state,
    after,
    limit = 50,
  }: {
    /**
     * The hosted agent name.
     */
    agent: string,
    /**
     * A platform tenant ID, or none for runs without a tenant.
     */
    tenant?: string,
    /**
     * Only facts in this state.
     */
    state?: 'active' | 'pending',
    /**
     * The next_after of the previous page.
     */
    after?: string,
    /**
     * Items to return in one page.
     */
    limit?: number,
  }): CancelablePromise<HostedAgentRunMemoryList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agents/{agent}/memories',
      path: {
        'agent': agent,
      },
      query: {
        'tenant': tenant,
        'state': state,
        'after': after,
        'limit': limit,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
   * Delete what a hosted agent remembers about a tenant.
   * @returns DeletedHostedAgentRunMemories The number of deleted facts.
   * @throws ApiError
   */
  public static deleteHostedAgentMemories({
    agent,
    tenant,
  }: {
    /**
     * The hosted agent name.
     */
    agent: string,
    /**
     * The tenant whose facts to delete. Use none for runs without a tenant.
     */
    tenant: string,
  }): CancelablePromise<DeletedHostedAgentRunMemories> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/agents/{agent}/memories',
      path: {
        'agent': agent,
      },
      query: {
        'tenant': tenant,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
   * Edit or accept a remembered fact.
   * @returns HostedAgentRunMemory The fact after the change.
   * @throws ApiError
   */
  public static updateHostedAgentMemory({
    agent,
    memory,
    requestBody,
  }: {
    /**
     * The hosted agent name.
     */
    agent: string,
    /**
     * The fact ID.
     */
    memory: string,
    /**
     * The change to the fact.
     */
    requestBody: ChangeHostedAgentRunMemoryRequest,
  }): CancelablePromise<HostedAgentRunMemory> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/agents/{agent}/memories/{memory}',
      path: {
        'agent': agent,
        'memory': memory,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Delete one remembered fact.
   * @returns void
   * @throws ApiError
   */
  public static deleteHostedAgentMemory({
    agent,
    memory,
  }: {
    /**
     * The hosted agent name.
     */
    agent: string,
    /**
     * The fact ID.
     */
    memory: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/agents/{agent}/memories/{memory}',
      path: {
        'agent': agent,
        'memory': memory,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
   * List hosted runs for the signed-in account, newest first.
   * Requires hosted agent access and read scope. The awaiting_approval filter selects running agents with at least one open tool request. The underlying run state remains running.
   * @returns HostedAgentRunList Runs and the cursor for the next page.
   * @throws ApiError
   */
  public static listHostedAgentRuns({
    agent,
    tenant,
    state,
    before,
    limit = 50,
  }: {
    /**
     * Only runs of this agent.
     */
    agent?: string,
    /**
     * Only runs for this tenant ID.
     */
    tenant?: string,
    /**
     * Only runs in this state.
     */
    state?: 'queued' | 'starting' | 'running' | 'verifying' | 'delivering' | 'succeeded' | 'failed' | 'cancelled' | 'timed_out' | 'out_of_memory' | 'awaiting_approval',
    /**
     * Return runs older than this run ID (the previous page's cursor).
     */
    before?: string,
    /**
     * Runs per page.
     */
    limit?: number,
  }): CancelablePromise<HostedAgentRunList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agent-runs',
      query: {
        'agent': agent,
        'tenant': tenant,
        'state': state,
        'before': before,
        'limit': limit,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
   * Read a hosted run.
   * The run's state and what it has used so far. Requires hosted agent access and read scope.
   * @returns HostedAgentRun The run with its state and timestamps.
   * @throws ApiError
   */
  public static getHostedAgentRun({
    id,
  }: {
    /**
     * Hosted agent run ID.
     */
    id: string,
  }): CancelablePromise<HostedAgentRun> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agent-runs/{id}',
      path: {
        'id': id,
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
   * Request cancellation. Started runs stop asynchronously.
   * Requires hosted agent access and deploy write scope.
   * @returns HostedAgentRun The run after the cancellation request.
   * @throws ApiError
   */
  public static cancelHostedAgentRun({
    id,
  }: {
    /**
     * Hosted agent run ID.
     */
    id: string,
  }): CancelablePromise<HostedAgentRun> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/agent-runs/{id}',
      path: {
        'id': id,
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
   * Choose another winner of a run that tried its task several times.
   * The run takes over the candidate's outputs, and a follow-up run
   * continues from its files while they are kept: 24 hours for a candidate
   * that did not win. The run's state does not change and its end is not
   * announced again. Any candidate that ended `succeeded` can be chosen,
   * also one that failed the checks or the test. Choosing the first winner
   * again takes the choice back. Requires hosted agent access and deploy
   * write scope.
   *
   * @returns HostedAgentRun The run with its new winner.
   * @throws ApiError
   */
  public static chooseHostedAgentRunWinner({
    id,
    requestBody,
  }: {
    /**
     * Hosted agent run ID.
     */
    id: string,
    requestBody: ChooseHostedAgentRunWinnerRequest,
  }): CancelablePromise<HostedAgentRun> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/agent-runs/{id}/winner',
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
        409: `The run did not fan out, has not ended, was cancelled, or the candidate is being delivered.`,
        422: `The run ID names no finished candidate, or the agent has no deliveries.`,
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
   * Read or follow a run's timeline.
   * The run's state changes, tool calls, approvals, model calls and
   * output volume in one order. Events hold metadata only: no prompts,
   * tool arguments, results or output text. An event with `has_content`
   * has them at `/v1/agent-runs/{id}/events/{seq}/content`. With `Accept:
   * text/event-stream` the response follows the run: each event is sent
   * with its `seq` as the event ID, and an `end` event closes the stream
   * once the run has ended. A stream closes after 5 minutes; reconnect
   * with `Last-Event-ID` to continue without a gap. Requires hosted
   * agent access and read scope.
   *
   * @returns HostedAgentRunEventList A page of events, oldest first, or the live stream.
   * @throws ApiError
   */
  public static listHostedAgentRunEvents({
    id,
    after,
    lastEventId,
    limit = 50,
  }: {
    /**
     * Hosted agent run ID.
     */
    id: string,
    /**
     * Return events after this `seq`. With `Last-Event-ID`, the later of the two applies.
     */
    after?: number,
    /**
     * The last event ID a reconnecting stream received.
     */
    lastEventId?: number,
    /**
     * Timeline events to return per page.
     */
    limit?: number,
  }): CancelablePromise<HostedAgentRunEventList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agent-runs/{id}/events',
      path: {
        'id': id,
      },
      headers: {
        'Last-Event-ID': lastEventId,
      },
      query: {
        'after': after,
        'limit': limit,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
   * Read what one event of a run read and wrote.
   * A tool's arguments or result, a model call's new messages and answer,
   * or the text the harness printed. Only runs of an agent version with
   * `record_content` have content. Credentials and common personal data
   * are replaced before it is stored, each side is shortened to 32 KiB,
   * and it is deleted after 7 days. Requires hosted agent access and
   * read scope.
   *
   * @returns HostedAgentRunEventContent The event's redacted content.
   * @throws ApiError
   */
  public static getHostedAgentRunEventContent({
    id,
    seq,
  }: {
    /**
     * Hosted agent run ID.
     */
    id: string,
    /**
     * The timeline event's `seq`.
     */
    seq: number,
  }): CancelablePromise<HostedAgentRunEventContent> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agent-runs/{id}/events/{seq}/content',
      path: {
        'id': id,
        'seq': seq,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
   * Read the result, file manifest and log tail of a finished run.
   * Available after the run finishes. Requires hosted agent access and read scope.
   * @returns HostedAgentOutputs The result, file manifest and log tail.
   * @throws ApiError
   */
  public static getHostedAgentRunOutputs({
    id,
  }: {
    /**
     * Hosted agent run ID.
     */
    id: string,
  }): CancelablePromise<HostedAgentOutputs> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agent-runs/{id}/outputs',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
   * Read the tool requests and decisions for a run.
   * Includes open, decided and expired requests. Requires hosted agent access and read scope.
   * @returns HostedAgentApprovalList Tool requests and decisions, oldest first.
   * @throws ApiError
   */
  public static listHostedAgentRunApprovals({
    id,
  }: {
    /**
     * Hosted agent run ID.
     */
    id: string,
  }): CancelablePromise<HostedAgentApprovalList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agent-runs/{id}/approvals',
      path: {
        'id': id,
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
   * Decide one open tool request. A closed request returns 409.
   * Approve or deny, with an optional note. Requires hosted agent access and deploy write scope.
   * @returns HostedAgentApproval The decided tool request.
   * @throws ApiError
   */
  public static decideHostedAgentRunApproval({
    id,
    approvalId,
    requestBody,
  }: {
    /**
     * Hosted agent run ID.
     */
    id: string,
    /**
     * Tool request ID from the run's approvals.
     */
    approvalId: string,
    requestBody: HostedAgentDecision,
  }): CancelablePromise<HostedAgentApproval> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/agent-runs/{id}/approvals/{approval_id}',
      path: {
        'id': id,
        'approval_id': approvalId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
   * Discover named baseline heads and current retained evidence health.
   * Read-only coherent snapshot, sorted by baseline name and bounded by the 20-name quota. Requires app read scope. Never runs workflows, checks assertions, repairs evidence or promotes. Evidence availability and renewal readiness are separate observations, not CI gate verdicts: historical baseline targets and baseline age remain allowed by CI. Renewal evaluates original run age and the current target against each promoted policy.
   * @returns ListStoredWorkflowLiveBaselinesResponse Current heads and current retained evidence observations; historical audit receipts remain immutable.
   * @throws ApiError
   */
  public static listStoredWorkflowLiveBaselines({
    slug,
    name,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow whose baseline catalog is being listed.
     */
    name: string,
  }): CancelablePromise<ListStoredWorkflowLiveBaselinesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/stored/{name}/live-baselines',
      path: {
        'slug': slug,
        'name': name,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Read the current named stored workflow baseline promotion receipt.
   * Read-only; requires app read scope. Records the exact suite, revision, actor, promotion time and reviewed coverage/age policy.
   * @returns StoredWorkflowLiveBaseline Current immutable promotion receipt; inspect retained evidence separately for current validity.
   * @throws ApiError
   */
  public static getStoredWorkflowLiveBaseline({
    slug,
    name,
    baseline,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow whose current baseline receipt is being read.
     */
    name: string,
    /**
     * Baseline name whose current promotion receipt is requested.
     */
    baseline: string,
  }): CancelablePromise<StoredWorkflowLiveBaseline> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/stored/{name}/live-baselines/{baseline}',
      path: {
        'slug': slug,
        'name': name,
        'baseline': baseline,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        410: `This baseline name is permanently retired; its retirement audit remains available from history.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Read the last 100 promotions for a named stored workflow baseline.
   * Newest revision first. History is immutable until bounded retention or stored workflow deletion. Requires app read scope.
   * @returns StoredWorkflowLiveBaselineHistory Bounded immutable promotion history, including the permanent retirement receipt when present.
   * @throws ApiError
   */
  public static getStoredWorkflowLiveBaselineHistory({
    slug,
    name,
    baseline,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow whose baseline audit history is being read.
     */
    name: string,
    /**
     * Baseline name whose immutable promotion and retirement history is requested.
     */
    baseline: string,
  }): CancelablePromise<StoredWorkflowLiveBaselineHistory> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/stored/{name}/live-baselines/{baseline}/history',
      path: {
        'slug': slug,
        'name': name,
        'baseline': baseline,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Deliberately promote passing retained evidence to a named baseline.
   * Requires deploy write scope. Atomically checks the explicit current target and version 2 required-case/evidence-age policy, compares expected_revision, appends an attributed receipt and changes the head. expected_revision 0 creates. An identical retained promotion ID replays its original receipt without moving the head or rechecking. Never executes or checks assertions. At most 20 active and 100 lifetime names per stored workflow, with 100 receipts per name; active current suite groups are pinned within the existing suite limit, while linked run retention still applies. Retired names cannot be reused; original promotion retries return historical receipts without reactivation.
   * @returns StoredWorkflowLiveBaseline Attributed promotion receipt for this request, replayed unchanged on an identical retained retry.
   * @throws ApiError
   */
  public static promoteStoredWorkflowLiveBaseline({
    slug,
    name,
    baseline,
    promotionId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow whose passing suite is being promoted.
     */
    name: string,
    /**
     * Release track to promote within this stored workflow; execution routing is unchanged.
     */
    baseline: string,
    /**
     * Stable caller-selected UUID. Retry uncertain requests only with the original ID and identical semantic request.
     */
    promotionId: string,
    requestBody: PromoteStoredWorkflowLiveBaselineRequest,
  }): CancelablePromise<StoredWorkflowLiveBaseline> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/workflows/stored/{name}/live-baselines/{baseline}/promotions/{promotion_id}',
      path: {
        'slug': slug,
        'name': name,
        'baseline': baseline,
        'promotion_id': promotionId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        410: `Promotion cannot reuse a retired baseline name. Choose a different active name explicitly.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Permanently retire a named baseline and release its evidence pin.
   * Requires deploy write scope and verified email. Atomically compares the positive expected revision and records the authenticated actor. Retirement permanently reserves the name, frees an active-name slot and releases its suite pin for normal retention; no evidence is immediately deleted. Promotion history remains available. Exact retries return the original retirement receipt. Old promotion retries never reactivate the name. At most 20 active and 100 lifetime names per stored workflow.
   * @returns StoredWorkflowLiveBaselineRetirement Attributed immutable retirement receipt.
   * @throws ApiError
   */
  public static retireStoredWorkflowLiveBaseline({
    slug,
    name,
    baseline,
    retirementId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow whose named baseline is being retired.
     */
    name: string,
    /**
     * Baseline name to retire permanently within this stored workflow.
     */
    baseline: string,
    /**
     * Stable caller-selected retirement UUID; preserve this ID and expected revision for uncertain retries.
     */
    retirementId: string,
    requestBody: RetireStoredWorkflowLiveBaselineRequest,
  }): CancelablePromise<StoredWorkflowLiveBaselineRetirement> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/workflows/stored/{name}/live-baselines/{baseline}/retirements/{retirement_id}',
      path: {
        'slug': slug,
        'name': name,
        'baseline': baseline,
        'retirement_id': retirementId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        410: `The requested baseline was previously retired by another retirement request. Read its audit history.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Start a durable live suite with explicit real-action confirmation.
   * Creates an immutable ordered selection and admits its first case atomically with the saved run link. Retry this same suite ID and body after a lost response. A retained start replay only reads progress; it never advances later cases. New IDs must be UUIDv7 generated within the last ten minutes. Existing metadata-only suites cannot be taken over.
   * @returns StoredWorkflowLiveSuite startStoredWorkflowLiveSuite returns the original suite identities and current server-derived observations.
   * @throws ApiError
   */
  public static startStoredWorkflowLiveSuite({
    slug,
    name,
    suiteId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Saved stored workflow whose managed suite is being started.
     */
    name: string,
    /**
     * Fresh UUIDv7 for creation; reuse the original ID for start recovery.
     */
    suiteId: string,
    /**
     * Frozen target, saved-case names and real-action confirmation.
     */
    requestBody: StartStoredWorkflowLiveSuiteRequest,
  }): CancelablePromise<StoredWorkflowLiveSuite> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/stored/{name}/live-suites/{suite_id}/start',
      path: {
        'slug': slug,
        'name': name,
        'suite_id': suiteId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Check retained results and admit at most one next case of a managed suite.
   * Requires explicit real-action confirmation on every call. Checks earlier original run IDs and stops on failed, unavailable, outdated or nonterminal results. The next admission and its immutable link commit together. Never recreates missing suites, replaces runs, resumes workflows or cancels them. Repeat while pending to observe execution; reopening history is read-only.
   * @returns StoredWorkflowLiveSuite advanceStoredWorkflowLiveSuite returns the original suite identities and current server-derived observations.
   * @throws ApiError
   */
  public static advanceStoredWorkflowLiveSuite({
    slug,
    name,
    suiteId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Saved stored workflow whose managed suite is being continued.
     */
    name: string,
    /**
     * Original retained managed suite ID; missing records are never recreated.
     */
    suiteId: string,
    /**
     * Explicit authorization to check and continue the original suite.
     */
    requestBody: AdvanceStoredWorkflowLiveSuiteRequest,
  }): CancelablePromise<StoredWorkflowLiveSuite> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/stored/{name}/live-suites/{suite_id}/advance',
      path: {
        'slug': slug,
        'name': name,
        'suite_id': suiteId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * List recent shared suite identities without executing or checking workflows.
   * @returns ListStoredWorkflowLiveSuitesResponse listStoredWorkflowLiveSuites returns safe retained suite metadata and server-derived observations.
   * @throws ApiError
   */
  public static listStoredWorkflowLiveSuites({
    slug,
    name,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Saved stored workflow whose shared verification suites are accessed.
     */
    name: string,
  }): CancelablePromise<ListStoredWorkflowLiveSuitesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/stored/{name}/live-suites',
      path: {
        'slug': slug,
        'name': name,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Compare recorded results in one read-only snapshot without executing or checking runs.
   * Cases match by name and require equal frozen definition/input/assertion hashes for regression or recovery classification. Historical target drift alone does not invalidate a report. Pending, missing, unchecked and stale reports are unknown. Added and removed refer to the suite selection. No release approval or CI gate is implied.
   * @returns StoredWorkflowLiveSuiteComparison Safe comparison of retained evidence, ordered by candidate cases followed by removed baseline cases.
   * @throws ApiError
   */
  public static compareStoredWorkflowLiveSuites({
    slug,
    name,
    suiteId,
    baselineId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow owning both retained suites.
     */
    name: string,
    /**
     * Candidate suite UUID; direction is baseline to candidate.
     */
    suiteId: string,
    /**
     * Baseline suite UUID within the same app and stored workflow.
     */
    baselineId: string,
  }): CancelablePromise<StoredWorkflowLiveSuiteComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/stored/{name}/live-suites/{suite_id}/compare/{baseline_id}',
      path: {
        'slug': slug,
        'name': name,
        'suite_id': suiteId,
        'baseline_id': baselineId,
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
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Read current retained suite results in a consistent database snapshot.
   * @returns StoredWorkflowLiveSuite getStoredWorkflowLiveSuite returns safe retained suite metadata and server-derived observations.
   * @throws ApiError
   */
  public static getStoredWorkflowLiveSuite({
    slug,
    name,
    suiteId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow owning the retained shared suite record.
     */
    name: string,
    /**
     * Stable caller-selected suite UUID. Retry the same immutable selection and ID to attach progress.
     */
    suiteId: string,
  }): CancelablePromise<StoredWorkflowLiveSuite> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/stored/{name}/live-suites/{suite_id}',
      path: {
        'slug': slug,
        'name': name,
        'suite_id': suiteId,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Save a frozen suite selection and monotonically attach existing run IDs; never execute workflows.
   * @returns StoredWorkflowLiveSuite saveStoredWorkflowLiveSuite returns safe retained suite metadata and server-derived observations.
   * @throws ApiError
   */
  public static saveStoredWorkflowLiveSuite({
    slug,
    name,
    suiteId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow owning the retained shared suite record.
     */
    name: string,
    /**
     * Stable caller-selected suite UUID. Retry the same immutable selection and ID to attach progress.
     */
    suiteId: string,
    /**
     * The frozen selection and existing run links to retain. No execution or verdict fields are accepted. Managed execution records cannot be modified here.
     */
    requestBody: SaveStoredWorkflowLiveSuiteRequest,
  }): CancelablePromise<StoredWorkflowLiveSuite> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/workflows/stored/{name}/live-suites/{suite_id}',
      path: {
        'slug': slug,
        'name': name,
        'suite_id': suiteId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * List recent live verifications and the current published deployment target.
   * @returns ListStoredWorkflowLiveVerificationsResponse listStoredWorkflowLiveVerifications returns safe verification identities and observations.
   * @throws ApiError
   */
  public static listStoredWorkflowLiveVerifications({
    slug,
    name,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow whose recent live verification history is requested.
     */
    name: string,
  }): CancelablePromise<ListStoredWorkflowLiveVerificationsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/stored/{name}/live-verifications',
      path: {
        'slug': slug,
        'name': name,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        422: `code: stored_workflow_invalid | validation_failed — the definition, revision, or request fields are invalid.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Explicitly execute one saved case input with atomic target fences and idempotency.
   * @returns StoredWorkflowLiveVerification startStoredWorkflowLiveVerification returns safe verification identities and observations.
   * @throws ApiError
   */
  public static startStoredWorkflowLiveVerification({
    slug,
    name,
    idempotencyKey,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow whose recent live verification history is requested.
     */
    name: string,
    /**
     * Stable request key; retry the same key and body to recover the original run.
     */
    idempotencyKey: string,
    requestBody: StartStoredWorkflowLiveVerificationRequest,
  }): CancelablePromise<StoredWorkflowLiveVerification> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/stored/{name}/live-verifications',
      path: {
        'slug': slug,
        'name': name,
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
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        422: `code: stored_workflow_invalid | validation_failed — the definition, revision, or request fields are invalid.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Read one verification without starting a run or evaluating live assertions.
   * @returns StoredWorkflowLiveVerification getStoredWorkflowLiveVerification returns safe verification identities and observations.
   * @throws ApiError
   */
  public static getStoredWorkflowLiveVerification({
    slug,
    name,
    runId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow containing the retained live verification to read.
     */
    name: string,
    /**
     * Specific workflow run whose live provenance is requested.
     */
    runId: string,
  }): CancelablePromise<StoredWorkflowLiveVerification> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/workflows/stored/{name}/live-verifications/{run_id}',
      path: {
        'slug': slug,
        'name': name,
        'run_id': runId,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        422: `code: stored_workflow_invalid | validation_failed — the definition, revision, or request fields are invalid.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Check terminal run outcomes against frozen live assertions and retain a safe summary.
   * @returns StoredWorkflowLiveVerification checkStoredWorkflowLiveVerification returns safe verification identities and observations.
   * @throws ApiError
   */
  public static checkStoredWorkflowLiveVerification({
    slug,
    name,
    runId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stored workflow whose frozen live assertions will be checked.
     */
    name: string,
    /**
     * Retained live run whose terminal outcomes will be evaluated.
     */
    runId: string,
  }): CancelablePromise<StoredWorkflowLiveVerification> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/workflows/stored/{name}/live-verifications/{run_id}/check',
      path: {
        'slug': slug,
        'name': name,
        'run_id': runId,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: stored_workflow_version_conflict | stored_workflow_ownership_conflict — reload a stale revision or explicitly confirm transfer of YAML ownership.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        422: `code: stored_workflow_invalid | validation_failed — the definition, revision, or request fields are invalid.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
}
