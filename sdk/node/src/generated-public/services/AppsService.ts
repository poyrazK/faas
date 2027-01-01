/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { APISandboxLibraryScenario } from '../models/APISandboxLibraryScenario.js';
import type { APISandboxLibraryScenarioSaveRequest } from '../models/APISandboxLibraryScenarioSaveRequest.js';
import type { APISandboxScenarioDraft } from '../models/APISandboxScenarioDraft.js';
import type { APISandboxScenarioLibraryResponse } from '../models/APISandboxScenarioLibraryResponse.js';
import type { APISandboxSuiteResponse } from '../models/APISandboxSuiteResponse.js';
import type { APISandboxSuiteSaveRequest } from '../models/APISandboxSuiteSaveRequest.js';
import type { AppBindingInventory } from '../models/AppBindingInventory.js';
import type { AppErrorRequestsResponse } from '../models/AppErrorRequestsResponse.js';
import type { AppErrorSampleResponse } from '../models/AppErrorSampleResponse.js';
import type { AppErrorsSummaryResponse } from '../models/AppErrorsSummaryResponse.js';
import type { AppHealthHistoryPage } from '../models/AppHealthHistoryPage.js';
import type { AppHealthResponse } from '../models/AppHealthResponse.js';
import type { ApplyAppScalingRequest } from '../models/ApplyAppScalingRequest.js';
import type { AppMetricsResponse } from '../models/AppMetricsResponse.js';
import type { AppOperationPreview } from '../models/AppOperationPreview.js';
import type { AppReleaseReview } from '../models/AppReleaseReview.js';
import type { AppResourceInventoryResponse } from '../models/AppResourceInventoryResponse.js';
import type { AppResponse } from '../models/AppResponse.js';
import type { AppRestartNotRunningResponse } from '../models/AppRestartNotRunningResponse.js';
import type { AppRestartResponse } from '../models/AppRestartResponse.js';
import type { AppScalingReceipt } from '../models/AppScalingReceipt.js';
import type { AppScalingSnapshot } from '../models/AppScalingSnapshot.js';
import type { AppSLOResponse } from '../models/AppSLOResponse.js';
import type { AppsMetricsResponse } from '../models/AppsMetricsResponse.js';
import type { AppStreamingStatus } from '../models/AppStreamingStatus.js';
import type { AppUsageSummaryResponse } from '../models/AppUsageSummaryResponse.js';
import type { AppWakeResponse } from '../models/AppWakeResponse.js';
import type { AppWakeTimelineResponse } from '../models/AppWakeTimelineResponse.js';
import type { BindingReleasePolicy } from '../models/BindingReleasePolicy.js';
import type { BindingVerificationReview } from '../models/BindingVerificationReview.js';
import type { BindingVerificationRun } from '../models/BindingVerificationRun.js';
import type { BindingVerificationRunDiagnostics } from '../models/BindingVerificationRunDiagnostics.js';
import type { BindingVerificationRunList } from '../models/BindingVerificationRunList.js';
import type { BindingVerificationRunStep } from '../models/BindingVerificationRunStep.js';
import type { BulkIssueActionRequest } from '../models/BulkIssueActionRequest.js';
import type { BulkIssueActionResponse } from '../models/BulkIssueActionResponse.js';
import type { CreateAppRequest } from '../models/CreateAppRequest.js';
import type { CreateBindingVerificationRunRequest } from '../models/CreateBindingVerificationRunRequest.js';
import type { CreateDeployTokenRequest } from '../models/CreateDeployTokenRequest.js';
import type { CreateIssueIngestTokenRequest } from '../models/CreateIssueIngestTokenRequest.js';
import type { CreateQueueBindingCanaryRequest } from '../models/CreateQueueBindingCanaryRequest.js';
import type { CreateRouteSplitRequest } from '../models/CreateRouteSplitRequest.js';
import type { CreateSLORequest } from '../models/CreateSLORequest.js';
import type { CreateSyntheticCheckRequest } from '../models/CreateSyntheticCheckRequest.js';
import type { CustomMetricListResponse } from '../models/CustomMetricListResponse.js';
import type { CustomMetricRequest } from '../models/CustomMetricRequest.js';
import type { DebugCompareRequest } from '../models/DebugCompareRequest.js';
import type { DebugCompareResponse } from '../models/DebugCompareResponse.js';
import type { DebugCoverageResponse } from '../models/DebugCoverageResponse.js';
import type { DebugCriticalPathHistoryResponse } from '../models/DebugCriticalPathHistoryResponse.js';
import type { DebugDependencyLatencyResponse } from '../models/DebugDependencyLatencyResponse.js';
import type { DebugRegressionActionRequest } from '../models/DebugRegressionActionRequest.js';
import type { DebugRegressionActionResponse } from '../models/DebugRegressionActionResponse.js';
import type { DebugRegressionReview } from '../models/DebugRegressionReview.js';
import type { DebugRegressionsResponse } from '../models/DebugRegressionsResponse.js';
import type { DebugReplayRequest } from '../models/DebugReplayRequest.js';
import type { DebugReplayResponse } from '../models/DebugReplayResponse.js';
import type { DebugRequestEvidenceResponse } from '../models/DebugRequestEvidenceResponse.js';
import type { DebugRolloutExplanation } from '../models/DebugRolloutExplanation.js';
import type { DebugRouteDiscovery } from '../models/DebugRouteDiscovery.js';
import type { DebugRouteRecoveryEvidence } from '../models/DebugRouteRecoveryEvidence.js';
import type { DebugRouteStartupGroup } from '../models/DebugRouteStartupGroup.js';
import type { DebugRunningResponse } from '../models/DebugRunningResponse.js';
import type { DebugStatusResponse } from '../models/DebugStatusResponse.js';
import type { DebugTelemetryListResponse } from '../models/DebugTelemetryListResponse.js';
import type { DebugTelemetryRequestItem } from '../models/DebugTelemetryRequestItem.js';
import type { DeletedAppListResponse } from '../models/DeletedAppListResponse.js';
import type { DeletedAppPurgeResponse } from '../models/DeletedAppPurgeResponse.js';
import type { DeletedAppSummary } from '../models/DeletedAppSummary.js';
import type { DeployTokenResponse } from '../models/DeployTokenResponse.js';
import type { EdgeProtectionResponse } from '../models/EdgeProtectionResponse.js';
import type { ExecutionPathHistoryResponse } from '../models/ExecutionPathHistoryResponse.js';
import type { GuardedDebugRegressionActionRequest } from '../models/GuardedDebugRegressionActionRequest.js';
import type { Issue } from '../models/Issue.js';
import type { IssueActionRequest } from '../models/IssueActionRequest.js';
import type { IssueCompoundAlertPolicy } from '../models/IssueCompoundAlertPolicy.js';
import type { IssueCompoundAlertPreview } from '../models/IssueCompoundAlertPreview.js';
import type { IssueDetail } from '../models/IssueDetail.js';
import type { IssueEvent } from '../models/IssueEvent.js';
import type { IssueEventResponse } from '../models/IssueEventResponse.js';
import type { IssueFrequencyAlertPolicy } from '../models/IssueFrequencyAlertPolicy.js';
import type { IssueImpactAlertPolicy } from '../models/IssueImpactAlertPolicy.js';
import type { IssueIngestToken } from '../models/IssueIngestToken.js';
import type { IssueLifecycleAlertPolicy } from '../models/IssueLifecycleAlertPolicy.js';
import type { IssueLifecycleAlertPreview } from '../models/IssueLifecycleAlertPreview.js';
import type { IssueOwnershipRules } from '../models/IssueOwnershipRules.js';
import type { IssueReleaseComparison } from '../models/IssueReleaseComparison.js';
import type { IssueSavedView } from '../models/IssueSavedView.js';
import type { IssueSourceMapsMetadata } from '../models/IssueSourceMapsMetadata.js';
import type { IssueSplitMatcher } from '../models/IssueSplitMatcher.js';
import type { IssueSplitPreview } from '../models/IssueSplitPreview.js';
import type { IssueSplitRule } from '../models/IssueSplitRule.js';
import type { IssueSplitRuleUndoRequest } from '../models/IssueSplitRuleUndoRequest.js';
import type { IssueSplitRuleUpdate } from '../models/IssueSplitRuleUpdate.js';
import type { IssueTeam } from '../models/IssueTeam.js';
import type { ListDeployTokensResponse } from '../models/ListDeployTokensResponse.js';
import type { ListIssueIngestTokensResponse } from '../models/ListIssueIngestTokensResponse.js';
import type { ListIssueSavedViewsResponse } from '../models/ListIssueSavedViewsResponse.js';
import type { ListIssuesResponse } from '../models/ListIssuesResponse.js';
import type { ListIssueTeamsResponse } from '../models/ListIssueTeamsResponse.js';
import type { PreAuthObservationsResponse } from '../models/PreAuthObservationsResponse.js';
import type { PreviewIssueCompoundAlertRequest } from '../models/PreviewIssueCompoundAlertRequest.js';
import type { PreviewIssueLifecycleAlertRequest } from '../models/PreviewIssueLifecycleAlertRequest.js';
import type { PrewarmIntentResponse } from '../models/PrewarmIntentResponse.js';
import type { PrewarmRequest } from '../models/PrewarmRequest.js';
import type { Problem } from '../models/Problem.js';
import type { PublishIssueSourceMapsRequest } from '../models/PublishIssueSourceMapsRequest.js';
import type { PutIssueSavedViewRequest } from '../models/PutIssueSavedViewRequest.js';
import type { PutIssueTeamRequest } from '../models/PutIssueTeamRequest.js';
import type { QueueBindingCanary } from '../models/QueueBindingCanary.js';
import type { ReleasePerformanceSnapshot } from '../models/ReleasePerformanceSnapshot.js';
import type { ReleasePerformanceSnapshotList } from '../models/ReleasePerformanceSnapshotList.js';
import type { RenameAppRequest } from '../models/RenameAppRequest.js';
import type { RequestAnalyticsResponse } from '../models/RequestAnalyticsResponse.js';
import type { RequestAnalyticsTimeseriesResponse } from '../models/RequestAnalyticsTimeseriesResponse.js';
import type { RequestAuditListResponse } from '../models/RequestAuditListResponse.js';
import type { RequestExecutionPathsResponse } from '../models/RequestExecutionPathsResponse.js';
import type { ReviewBindingVerificationRequest } from '../models/ReviewBindingVerificationRequest.js';
import type { RotateDeployTokenRequest } from '../models/RotateDeployTokenRequest.js';
import type { RotateDeployTokenResponse } from '../models/RotateDeployTokenResponse.js';
import type { RouteCustomerUsageResponse } from '../models/RouteCustomerUsageResponse.js';
import type { RouteResourcesResponse } from '../models/RouteResourcesResponse.js';
import type { RouteSplit } from '../models/RouteSplit.js';
import type { RouteSplitsResponse } from '../models/RouteSplitsResponse.js';
import type { RuntimeConfigRestartStatusResponse } from '../models/RuntimeConfigRestartStatusResponse.js';
import type { RuntimePolicyStatusResponse } from '../models/RuntimePolicyStatusResponse.js';
import type { SaveReleasePerformanceSnapshotRequest } from '../models/SaveReleasePerformanceSnapshotRequest.js';
import type { ServiceBindingExplanation } from '../models/ServiceBindingExplanation.js';
import type { ServiceWakeAheadResponse } from '../models/ServiceWakeAheadResponse.js';
import type { SetBindingReleasePolicyRequest } from '../models/SetBindingReleasePolicyRequest.js';
import type { SetObjectStorageBindingReleasePolicyRequest } from '../models/SetObjectStorageBindingReleasePolicyRequest.js';
import type { SetQueueBindingReleasePolicyRequest } from '../models/SetQueueBindingReleasePolicyRequest.js';
import type { SetServiceWakeAheadRequest } from '../models/SetServiceWakeAheadRequest.js';
import type { SLOResponse } from '../models/SLOResponse.js';
import type { SlowRoutesResponse } from '../models/SlowRoutesResponse.js';
import type { SourceReviewRequest } from '../models/SourceReviewRequest.js';
import type { SourceReviewResponse } from '../models/SourceReviewResponse.js';
import type { StopAppScopeResponse } from '../models/StopAppScopeResponse.js';
import type { SyntheticCheckResponse } from '../models/SyntheticCheckResponse.js';
import type { UpdateAppRequest } from '../models/UpdateAppRequest.js';
import type { UpdateIssueCompoundAlertPolicyRequest } from '../models/UpdateIssueCompoundAlertPolicyRequest.js';
import type { UpdateIssueFrequencyAlertPolicyRequest } from '../models/UpdateIssueFrequencyAlertPolicyRequest.js';
import type { UpdateIssueImpactAlertPolicyRequest } from '../models/UpdateIssueImpactAlertPolicyRequest.js';
import type { UpdateIssueLifecycleAlertPolicyRequest } from '../models/UpdateIssueLifecycleAlertPolicyRequest.js';
import type { UpdateSyntheticCheckRequest } from '../models/UpdateSyntheticCheckRequest.js';
import type { WakeTimelineResponse } from '../models/WakeTimelineResponse.js';
import type { CancelablePromise } from '../../generated/core/CancelablePromise.js';
import { OpenAPI } from '../../generated/core/OpenAPI.js';
import { request as __request } from '../../generated/core/request.js';
export class AppsService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * Read a scope's stored binding release policy.
   * Requires apps:read or admin and completed MFA. Defaults to off with revision 0. No probes or provider calls occur.
   * @returns BindingReleasePolicy Stored policy, or the disabled default.
   * @throws ApiError
   */
  public static getBindingReleasePolicy({
    slug,
    scope = 'default',
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Exact deployment scope. Omit to select default.
     */
    scope?: string,
  }): CancelablePromise<BindingReleasePolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/bindings/release-policy',
      path: {
        'slug': slug,
      },
      query: {
        'scope': scope,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
   * Replace a binding release policy using its current revision.
   * Requires deploy:write or admin and completed MFA. expected_revision is
   * mandatory (0 initially); each accepted write increments it. Enforcement
   * requires complete fresh verification on every deployment gaining traffic,
   * including through redistribution. Promotion, direct traffic PATCH and
   * canary advance evaluate the policy; request flags may only strengthen it.
   * New candidates must be admitted with explicit zero traffic. Automatic
   * cutovers, legacy recovery and project release graph switches fail closed
   * until they support binding fences. Policies with storage requirements must use
   * release-policy-with-object-storage for updates, including explicit clearing.
   * Policies with queue requirements must use release-policy-with-queues and
   * explicitly retain or clear every queue and storage requirement.
   * To recover without evidence, explicitly
   * set off with the current revision and a reason, then retry. Every update
   * has durable policy history. Existing traffic is not changed by this call.
   *
   * @returns BindingReleasePolicy Saved policy with incremented revision.
   * @throws ApiError
   */
  public static setBindingReleasePolicy({
    slug,
    requestBody,
    scope = 'default',
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SetBindingReleasePolicyRequest,
    /**
     * Exact deployment scope. Omit to select default.
     */
    scope?: string,
  }): CancelablePromise<BindingReleasePolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/bindings/release-policy',
      path: {
        'slug': slug,
      },
      query: {
        'scope': scope,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
   * Replace release policy including required object-storage operations.
   * Requires deploy:write or admin and completed MFA. Uses the same revision
   * compare-and-set and traffic fences as release-policy. Explicit
   * object_storage_requirements is required; an empty object clears it.
   * Keys are managed environment prefixes in this scope (at most 32), values
   * are read, write or read_write. Missing bindings, insufficient permissions,
   * stale evidence, incomplete stages and mismatched operations block traffic.
   * Read accepts the legacy listing canary; write requires upload and cleanup;
   * read_write also requires byte-for-byte download. Current application ACKs
   * are independently required when configured. This call only records policy;
   * neither policy updates nor promotion initiate storage writes. Old servers
   * return 404 on this route rather than silently dropping the requirements.
   *
   * @returns BindingReleasePolicy Updated object-storage release requirements and the new policy revision.
   * @throws ApiError
   */
  public static setObjectStorageBindingReleasePolicy({
    slug,
    requestBody,
    scope = 'default',
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SetObjectStorageBindingReleasePolicyRequest,
    /**
     * Deployment scope whose object-storage release policy will be replaced. Omit for default.
     */
    scope?: string,
  }): CancelablePromise<BindingReleasePolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/bindings/release-policy-with-object-storage',
      path: {
        'slug': slug,
      },
      query: {
        'scope': scope,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
   * Explain service authorization for an exact caller deployment.
   * Read-only policy and routing observation using the gateway app authorizer,
   * managed environment binding resolver and project release resolver. Requires
   * apps:read or admin and completed MFA. The deployment must belong to the
   * selected app. Its environment is inferred; scope, when supplied, asserts
   * that environment. Managed deployments never fall back to global app names.
   * Target identities are returned only within the selected account. Policy
   * denials and incomplete contexts return 200 with result denied or
   * indeterminate. Missing or foreign caller deployments return 404. Previews,
   * qualification guests and development bridges are not evaluated. No tasks,
   * guest requests, writes or provider calls occur. Separate metadata reads
   * are not an atomic snapshot, caller authentication, runtime adoption or
   * connectivity evidence. Unpinned routes do not select a target deployment.
   * Responses use Cache-Control: no-store.
   *
   * @returns ServiceBindingExplanation Sanitized policy and routing explanation, without connectivity claims.
   * @throws ApiError
   */
  public static explainAppServiceBinding({
    slug,
    service,
    deploymentId,
    scope,
    method = 'GET',
    path = '/',
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Logical service workload for managed deployments, otherwise target app slug.
     */
    service: string,
    /**
     * Exact app-owned caller deployment UUID. This selector does not establish live caller identity.
     */
    deploymentId: string,
    /**
     * Optional assertion of the selected deployment environment. A mismatch produces a denied explanation.
     */
    scope?: string,
    /**
     * HTTP method to evaluate against the target scope.
     */
    method?: string,
    /**
     * Origin-form request path. Ambiguous paths are rejected; query values are omitted from the report.
     */
    path?: string,
  }): CancelablePromise<ServiceBindingExplanation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/bindings/services/{service}/explanation',
      path: {
        'slug': slug,
        'service': service,
      },
      query: {
        'deployment_id': deploymentId,
        'scope': scope,
        'method': method,
        'path': path,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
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
   * Inspect all runtime resource bindings attached to an app.
   * Service entries use the selected deployment's frozen environment graph
   * when managed; without deployment_id the current live deployment is selected.
   * Logical service names remain distinct from physical target app identities.
   * service_context reports the reviewed route and a context revision, never
   * connectivity evidence. Ordinary task-probe verification of managed services
   * is unsupported and app-scoped receipts are excluded. Managed target routes
   * cannot be overridden through service_targets. Invalid frozen context or
   * unreadable routes make complete=false without falling back to app settings.
   * Read-only, best-effort metadata for service, PostgreSQL, object-storage,
   * queue and outbound bindings. Requires apps:read or admin. PostgreSQL
   * sections additionally require managed-postgres:read or admin; object
   * storage sections require storage:manage or admin, matching the existing
   * compute-binding read surface. MFA-pending sessions are rejected.
   * Missing permissions and failed sections appear as structured issues in
   * a 200 response with complete=false; successfully read sections remain.
   * An unconfigured managed PostgreSQL feature is a warning. Other issues
   * have error severity. No provider calls, workload probes or writes occur.
   * State describes configuration/provisioning, not applied runtime health.
   * Runtime status is unknown unless a scheduler queue observation exists;
   * verification status includes durable service, PostgreSQL and object-storage task-guest canary results. GeneratedAt is collection time, not a
   * promise of an atomic snapshot. Credential material and raw errors are
   * excluded. Responses use Cache-Control: no-store.
   *
   * @returns AppBindingInventory Complete or partial binding inventory, without credentials.
   * @throws ApiError
   */
  public static getAppBindingInventory({
    slug,
    deploymentId,
    serviceTargets,
    scope,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Select the service namespace and evidence for this exact app-owned, materialized live deployment, including zero-traffic candidates. No fallback to evidence from another deployment. Omit to use the manual-task selection.
     */
    deploymentId?: string,
    /**
     * JSON object mapping declared service names to exact live deployment UUIDs in the caller scope. Requires deployment_id. Target evidence is isolated from ordinary any-replica evidence. Does not change routes or grant access.
     */
    serviceTargets?: string,
    /**
     * Filter database and bucket binding scopes. Omit to include all scopes. App-wide service, queue and outbound bindings always remain included.
     */
    scope?: string,
  }): CancelablePromise<AppBindingInventory> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/bindings',
      path: {
        'slug': slug,
      },
      query: {
        'deployment_id': deploymentId,
        'service_targets': serviceTargets,
        'scope': scope,
      },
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
   * List apps on the account.
   * @returns AppResponse Apps on the account.
   * @throws ApiError
   */
  public static listApps(): CancelablePromise<Array<AppResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps',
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
   * Create an app.
   * @returns AppResponse The new app.
   * @throws ApiError
   */
  public static createApp({
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App creation payload (slug, type, runtime, RAM, …). See CreateAppRequest schema.
     */
    requestBody: CreateAppRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<AppResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: plan_limit_apps | plan_limit_ram | plan_limit_concurrency | plan_min_instances_not_allowed | plan_limit_secrets | plan_cron_quota | app_layer_too_large | image_egress_denied | email_verification_required`,
        409: `code: conflict`,
        422: `code: invalid_cpu_ram_pair — explicit ram_mb and vcpu do not match the canonical shape for the account plan.`,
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
   * Fetch one app.
   * @returns AppResponse The app.
   * @throws ApiError
   */
  public static getApp({
    slug,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Read or edit desired settings in this project environment. New deployments pin the revision; existing deployments keep their settings. Omit for legacy app settings.
     */
    environment?: string,
  }): CancelablePromise<AppResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}',
      path: {
        'slug': slug,
      },
      query: {
        'environment': environment,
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
   * Partial-update an app.
   * @returns AppResponse The updated app.
   * @throws ApiError
   */
  public static updateApp({
    slug,
    requestBody,
    environment,
    ifWorkloadRevision,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Patch payload — every field is optional; omitted fields are unchanged. See UpdateAppRequest.
     */
    requestBody: UpdateAppRequest,
    /**
     * Edit desired workload settings in a registered project environment; deploy again to test the revision. Omit to update legacy app settings.
     */
    environment?: string,
    /**
     * Optional expected desired revision when editing an environment; zero means no revision exists. Protected environments require an approved plan or promotion.
     */
    ifWorkloadRevision?: number,
  }): CancelablePromise<AppResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/apps/{slug}',
      path: {
        'slug': slug,
      },
      headers: {
        'If-Workload-Revision': ifWorkloadRevision,
      },
      query: {
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: plan_limit_apps | plan_limit_ram | plan_limit_concurrency | plan_min_instances_not_allowed | plan_limit_secrets | plan_cron_quota | app_layer_too_large | image_egress_denied`,
        404: `code: not_found`,
        409: `Conflict; deploy_settings_conflict means the guarded app, deployment or targeted settings changed and no settings were updated.`,
        422: `code: invalid_min_instances — must be in [0, plan max_concurrency].`,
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
   * Delete an app.
   * @returns void
   * @throws ApiError
   */
  public static deleteApp({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}',
      path: {
        'slug': slug,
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
   * Check whether runtime policy changes have reached their serving consumers.
   * Reports desired/applied positions for the gateway request envelope,
   * gateway app-cache and traffic policy, edge rules, account CORS presets,
   * explicit response-cache purges, app egress allowlists on nodes hosting
   * live instances, and scheduler scaling-policy observation. The
   * `request_policy` component covers app-row request settings such as
   * request timeout and concurrency, and excludes deployment-traffic
   * revisions. A response-cache purge is active only after every serving
   * gateway has invalidated its local cache and optional shared tier. The
   * top-level state and gateway counts remain the app-cache/traffic
   * projection; use each named component for its own convergence state.
   * `active` requires fresh observations from every relevant serving
   * consumer. The egress allowlist is replayed from current app state by
   * the scheduler if a notification is missed. Scheduler scaling `active` means
   * the owning scheduler loaded the policy, not that the replica target was
   * reached. This does not attest host-level firewall policy or guest
   * configuration.
   * `unverified` means no revision or no relevant serving fleet can be observed.
   * Gateway policy acknowledgements belong to the current process generation
   * and require a fresh serving report. Replacement clears convergence until
   * the new consumers replay. `traffic_runtime` reports compute gateway wiring
   * separately; fresh wiring does not prove request enforcement. The optional
   * `wait` applies to policy convergence only.
   *
   * @returns RuntimePolicyStatusResponse Current application state; pending remains possible after wait expires.
   * @throws ApiError
   */
  public static getRuntimePolicyStatus({
    slug,
    wait,
    edgeRulesScope = 'app',
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Optional bounded wait for active state, up to 10s.
     */
    wait?: string,
    /**
     * Account scope covers all owned app rules, including wildcards and a conservative revision floor for unknown historical owners. Fleet scope includes all mutations.
     */
    edgeRulesScope?: 'app' | 'account' | 'fleet',
  }): CancelablePromise<RuntimePolicyStatusResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/policy/status',
      path: {
        'slug': slug,
      },
      query: {
        'wait': wait,
        'edge_rules_scope': edgeRulesScope,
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
   * List account-owned retained deleted apps.
   * Bounded lifecycle inventory; never includes another account's tombstones.
   * Eligibility does not reserve quota or capacity. Use the returned deadline
   * and evaluation time, not a deadline inferred from the browser clock.
   *
   * @returns DeletedAppListResponse One bounded account-owned page.
   * @throws ApiError
   */
  public static listDeletedApps({
    limit = 25,
    cursor,
  }: {
    /**
     * Maximum records in this account-owned page.
     */
    limit?: number,
    /**
     * Opaque cursor from this account and inventory order. Restart when rejected.
     */
    cursor?: string,
  }): CancelablePromise<DeletedAppListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deleted-apps',
      query: {
        'limit': limit,
        'cursor': cursor,
      },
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read one account-owned deleted app before restore review.
   * Returns current lifecycle evidence for the exact owned retained ID; foreign and restored IDs are absent.
   * @returns DeletedAppSummary Current lifecycle evidence; active or foreign apps return 404.
   * @throws ApiError
   */
  public static getDeletedApp({
    id,
  }: {
    /**
     * Exact deleted-app ID returned by this account's inventory.
     */
    id: string,
  }): CancelablePromise<DeletedAppSummary> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deleted-apps/{id}',
      path: {
        'id': id,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Restore an identified app within its retained deletion window.
   * Requires deploy-write, MFA completion and trusted browser origin for cookie
   * authentication. Rechecks identity, deadline, purge claim, quota and capacity.
   * This operation has no idempotent replay receipt. After an uncertain response,
   * reconcile exact-ID reads; never automatically retry or fall back to slug restore.
   * Success acknowledges restoration, not execution health.
   *
   * @returns AppResponse The restored exact app.
   * @throws ApiError
   */
  public static restoreDeletedApp({
    id,
    requestBody,
  }: {
    /**
     * Exact account-owned deleted-app ID; never resolved to a replacement slug.
     */
    id: string,
    /**
     * Optional empty object; no dry-run or other fields are accepted.
     */
    requestBody?: Record<string, any>,
  }): CancelablePromise<AppResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deleted-apps/{id}/restore',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Permanently remove a deleted app now, freeing its slug.
   * Ends the app's restore window at once and removes the app and its stored
   * artifacts, so the same account can reuse the slug (for example to redeploy
   * a Compose project after a teardown). This cannot be undone. Requires
   * deploy-write, MFA completion and trusted browser origin for cookie
   * authentication. Refused with 409 app_not_purgeable, before the window
   * closes, while the app still has object storage buckets. When something
   * else still holds the app the response is 202 with pending_reason; the
   * window stays closed and the grace sweep finishes the purge.
   *
   * @returns DeletedAppPurgeResponse The app is gone and its slug is free for this account.
   * @throws ApiError
   */
  public static purgeDeletedApp({
    id,
    requestBody,
  }: {
    /**
     * Exact account-owned deleted-app ID to remove permanently, from the deleted-app inventory.
     */
    id: string,
    /**
     * Optional empty object; no fields are accepted.
     */
    requestBody?: Record<string, any>,
  }): CancelablePromise<DeletedAppPurgeResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deleted-apps/{id}/purge',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Restore an app during its deletion grace window.
   * Bodyless legacy callers remain supported. An optional expected_app_id
   * fences the selected identity on updated servers. For mixed-version
   * safety, use the dedicated deleted-app ID route instead of relying on
   * legacy body handling. This route has no idempotent replay receipt.
   *
   * @returns AppResponse The restored app.
   * @throws ApiError
   */
  public static restoreApp({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Optional reviewed app identity on updated servers; bodyless callers remain compatible.
     */
    requestBody?: {
      expected_app_id?: string;
    },
  }): CancelablePromise<AppResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/restore',
      path: {
        'slug': slug,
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
   * List deploy tokens for an app.
   * @returns ListDeployTokensResponse Deploy-token metadata. Plaintexts are never returned by list.
   * @throws ApiError
   */
  public static listDeployTokens({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ListDeployTokensResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deploy-tokens',
      path: {
        'slug': slug,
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
   * Create a deploy token scoped to this app.
   * @returns DeployTokenResponse Token metadata and plaintext. Capture plaintext immediately; it is never returned again.
   * @throws ApiError
   */
  public static createDeployToken({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody?: CreateDeployTokenRequest,
  }): CancelablePromise<DeployTokenResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deploy-tokens',
      path: {
        'slug': slug,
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
   * Revoke an app deploy token.
   * @returns void
   * @throws ApiError
   */
  public static revokeDeployToken({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Deploy-token identifier returned by the list or create endpoint.
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/deploy-tokens/{id}',
      path: {
        'slug': slug,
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
   * Rotate an app deploy token.
   * @returns RotateDeployTokenResponse New token metadata and plaintext. The predecessor is revoked atomically.
   * @throws ApiError
   */
  public static rotateDeployToken({
    slug,
    id,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Deploy-token identifier to rotate, returned by the list or create endpoint.
     */
    id: string,
    requestBody?: RotateDeployTokenRequest,
  }): CancelablePromise<RotateDeployTokenResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deploy-tokens/{id}/rotate',
      path: {
        'slug': slug,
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
   * List the app's pushed custom metrics
   * Returns every stored custom metric for the app, including rows whose last push is older than the freshness window. Stale rows are returned with `stale: true` rather than hidden — an operator debugging "why isn't my custom target scaling" needs to see that the value is old, because a hidden expired row looks identical to a missing one. Distinct from GET /v1/apps/{slug}/metrics, which serves the per-app Prometheus rollup of what the PLATFORM measured.
   * @returns CustomMetricListResponse The app's custom metrics.
   * @throws ApiError
   */
  public static listCustomMetrics({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<CustomMetricListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/custom-metrics',
      path: {
        'slug': slug,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Push a custom application metric
   * Upserts one customer-pushed gauge, used as a scaling signal by a `metric: custom` target. The caller is frequently NOT the app — a cron, a database trigger, or the customer's own infrastructure — which is the point: a parked app has no process, so a scale-to-zero platform whose custom signal required a running instance could never scale from zero on it. The value is FLEET-TOTAL; the scheduler computes ceil(value / target). Pushing a name the app already holds always succeeds (it is an upsert); only a NEW name can hit the per-app cap.
   * @returns void
   * @throws ApiError
   */
  public static putCustomMetric({
    slug,
    name,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Metric name. Must match [a-z][a-z0-9_]{0,62}.
     */
    name: string,
    requestBody: CustomMetricRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/custom-metrics/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
        422: `code: validation | custom_metric_limit — a malformed name or value, or a push of a NEW metric name by an app already at MaxCustomMetricsPerApp. A push to an EXISTING name never produces the limit error: it is an upsert and cannot grow the count.`,
      },
    });
  }
  /**
   * Delete a custom application metric
   * Removes one stored gauge, freeing a slot against the per-app cap. Deleting a name that does not exist returns 204, not 404: the caller's intent is "this metric is gone", which is already true, and a 404 would make a retry of a successful delete look like a failure.
   * @returns void
   * @throws ApiError
   */
  public static deleteCustomMetric({
    slug,
    name,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Metric name. Must match [a-z][a-z0-9_]{0,62}.
     */
    name: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/custom-metrics/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * List the app's customer-defined SLOs
   * Returns every SLO defined on the app, name-ordered. Distinct from GET /v1/apps/{slug}/slo, which reports the fixed 99.5% availability panel.
   * @returns SLOResponse The app's SLO definitions.
   * @throws ApiError
   */
  public static listSlOs({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<Array<SLOResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/slos',
      path: {
        'slug': slug,
      },
      errors: {
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Define an SLO on the app
   * Creates an availability or latency SLO with an objective between 90% and 99.99% over a rolling 7- or 30-day window. Latency thresholds are limited to the gateway histogram bucket bounds so attainment is exact. An app can hold at most 10 SLOs.
   * @returns SLOResponse The SLO was created.
   * @throws ApiError
   */
  public static createSlo({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateSLORequest,
  }): CancelablePromise<SLOResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/slos',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
        409: `The app already has an SLO with this name.`,
        422: `The app is at its SLO cap; the problem carries limit and observed.`,
      },
    });
  }
  /**
   * Get one customer-defined SLO and its error budget
   * Returns one SLO definition with its status: attainment and budget remaining over the window from hourly history, and live 1h/6h burn rates. An id belonging to another app returns 404.
   * @returns SLOResponse The SLO definition.
   * @throws ApiError
   */
  public static getSlo({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * SLO identifier returned when the SLO was created.
     */
    id: string,
  }): CancelablePromise<SLOResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/slos/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      errors: {
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Delete a customer-defined SLO
   * Removes the SLO and frees a slot against the per-app cap.
   * @returns void
   * @throws ApiError
   */
  public static deleteSlo({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * SLO identifier returned when the SLO was created.
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/slos/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
    });
  }
  /**
   * List the app's synthetic checks
   * Returns every scheduled HTTP check defined on the app, name-ordered.
   * @returns SyntheticCheckResponse The app's synthetic checks.
   * @throws ApiError
   */
  public static listSyntheticChecks({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<Array<SyntheticCheckResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/synthetics',
      path: {
        'slug': slug,
      },
      errors: {
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Define a synthetic check on the app
   * Schedules a GET or HEAD request to a path on the app's own hostname every 5, 15, or 60 minutes, through the public edge. A probe that wakes a parked app is billed like any request. An app can have at most 5 checks.
   * @returns SyntheticCheckResponse The check was created and will run within one interval.
   * @throws ApiError
   */
  public static createSyntheticCheck({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateSyntheticCheckRequest,
  }): CancelablePromise<SyntheticCheckResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/synthetics',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
        409: `The app already has a synthetic check with this name.`,
        422: `The app is at its synthetic check cap; the problem carries limit and observed.`,
      },
    });
  }
  /**
   * Get one synthetic check and its recent results
   * Returns one check definition with 24-hour and 7-day uptime, 24-hour p95 latency, and the last 20 runs. An id belonging to another app returns 404.
   * @returns SyntheticCheckResponse The check definition.
   * @throws ApiError
   */
  public static getSyntheticCheck({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Synthetic check identifier returned when the check was created.
     */
    id: string,
  }): CancelablePromise<SyntheticCheckResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/synthetics/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      errors: {
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Pause or resume a synthetic check
   * Sets whether the check runs. To change its path, schedule or expectations, delete and recreate it.
   * @returns SyntheticCheckResponse The updated check.
   * @throws ApiError
   */
  public static updateSyntheticCheck({
    slug,
    id,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Synthetic check identifier returned when the check was created.
     */
    id: string,
    requestBody: UpdateSyntheticCheckRequest,
  }): CancelablePromise<SyntheticCheckResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/apps/{slug}/synthetics/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Delete a synthetic check
   * Removes the check and its run history.
   * @returns void
   * @throws ApiError
   */
  public static deleteSyntheticCheck({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Synthetic check identifier returned when the check was created.
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/synthetics/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      errors: {
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Observe-mode decisions for each configured pre-auth policy.
   * Read-only security telemetry, available on every app plan. Each policy
   * reports how often observe mode would have blocked a request and the
   * final response class of those requests. A 2xx response is a possible
   * false-positive signal, not proof that the requester was legitimate.
   * Route policy IDs are bounded slots (route_0..route_15 and
   * failures_0..failures_15). Reordering or replacing routes within the
   * requested range can mix counts from different configurations;
   * use a window after the last policy edit. Empty counts may mean no
   * traffic. On Prometheus failure,
   * source starts with `degraded:` and counts are zero.
   *
   * @returns PreAuthObservationsResponse Per-policy shadow decisions and final response classes.
   * @throws ApiError
   */
  public static getAppPreAuthObservations({
    slug,
    range = '5m',
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Time window for the returned policy observations. Defaults to five minutes.
     */
    range?: '5m' | '15m' | '1h' | '6h' | '24h' | '7d' | '15d',
  }): CancelablePromise<PreAuthObservationsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/pre-auth-observations',
      path: {
        'slug': slug,
      },
      query: {
        'range': range,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Summarize what the edge rejected for an app.
   * Read-only security telemetry from the per-app gateway counters that
   * the edge security alert presets evaluate: pre-auth source-limit
   * decisions, kind=validate mismatches by mode, and requests answered by
   * the other edge gates (JWT, IP, geo, ingress, body limits, throttles)
   * by gate and status. On Prometheus failure, source starts with
   * `degraded:` and counts are zero.
   *
   * @returns EdgeProtectionResponse Edge rejection counts for the range.
   * @throws ApiError
   */
  public static getAppEdgeProtection({
    slug,
    range = '1h',
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Time window. Defaults to one hour.
     */
    range?: '5m' | '15m' | '1h' | '6h' | '24h' | '7d' | '15d',
  }): CancelablePromise<EdgeProtectionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/edge-protection',
      path: {
        'slug': slug,
      },
      query: {
        'range': range,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Read an atomic app configuration and release review
   * @returns AppReleaseReview Configuration and selected-scope release identities for reviewed staging
   * @throws ApiError
   */
  public static getAppReleaseReview({
    slug,
    environment,
  }: {
    /**
     * Application slug for release review.
     */
    slug: string,
    /**
     * Registered named environment in the app's project; omit for default.
     */
    environment?: string,
  }): CancelablePromise<AppReleaseReview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/release-review',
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
   * Explain observed app serving health.
   * Read-only assessment of selected-scope HTTP serving deployments,
   * replica readiness, node evidence and the last 5 minutes of request
   * telemetry scoped to current traffic-bearing releases in the selected scope. It never wakes
   * or probes a workload. Structural evidence is available on every plan;
   * request telemetry follows the existing Hobby+ metrics entitlement.
   * Missing, failed, stale or truncated evidence cannot confirm health.
   * A failed latest release does not erase older serving evidence.
   * Scale-to-zero idle is expected when no warm replicas are required.
   * Worker and job execution health is not assessed.
   * Requires apps:read or admin scope. No MFA required.
   *
   * @returns AppHealthResponse Evidence assessment, including unknown checks.
   * @throws ApiError
   */
  public static getAppHealth({
    slug,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Registered app environment whose serving health is observed; omit for its default environment.
     */
    environment?: string,
  }): CancelablePromise<AppHealthResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/health',
      path: {
        'slug': slug,
      },
      query: {
        'environment': environment,
      },
      errors: {
        401: `Authentication required.`,
        403: `Read scope required.`,
        404: `App not found for this account.`,
        429: `Rate limit exceeded.`,
      },
    });
  }
  /**
   * Read recorded app health changes.
   * Requires apps:read or admin; no MFA required. Background collection
   * records default HTTP serving assessments independently of dashboard
   * reads, without waking or probing workloads. Baseline, meaningful
   * changes and expired-evidence gaps are newest first. Times describe
   * observations or evidence expiry, not exact incident start/end times.
   * Retains up to 100 entries within 4 MiB and 30 days per app; each entry
   * is bounded to 64 KiB. Missing, foreign, aged or pruned cursors return
   * 404. Latest retains its original time; collector_fresh is false when
   * unavailable or expired. Reads never create or refresh stored evidence.
   *
   * @returns AppHealthHistoryPage Recorded observations and collection freshness; Cache-Control no-store.
   * @returns Problem Invalid page parameters, access denial, missing cursor, or unavailable storage.
   * @throws ApiError
   */
  public static listAppHealthHistory({
    slug,
    limit = 20,
    before,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Maximum number of retained observations to return.
     */
    limit?: number,
    /**
     * ID of the last retained entry from the preceding page.
     */
    before?: string,
  }): CancelablePromise<AppHealthHistoryPage | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/health/history',
      path: {
        'slug': slug,
      },
      query: {
        'limit': limit,
        'before': before,
      },
    });
  }
  /**
   * Per-app request metrics.
   * Time-windowed rollup of one app's gateway activity. The `range`
   * parameter is a closed vocabulary bounded by Prometheus
   * retention (`prom_retention_days: 15`):
   *
   * `5m` (default) | `15m` | `1h` | `6h` | `24h` | `7d` | `15d`
   *
   * Wake latency (`wake_p95_ms`) is the FLEET p95
   * (`gateway_wake_latency_seconds` is unlabeled). On Prometheus
   * failure the endpoint returns 200 with zeroed fields and
   * `source: "degraded: <reason>"`, matching the public status
   * page contract.
   *
   * @returns AppMetricsResponse The metrics snapshot.
   * @throws ApiError
   */
  public static getAppMetrics({
    slug,
    range = '5m',
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Time window. Default `5m`.
     */
    range?: '5m' | '15m' | '1h' | '6h' | '24h' | '7d' | '15d',
  }): CancelablePromise<AppMetricsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/metrics',
      path: {
        'slug': slug,
      },
      query: {
        'range': range,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `Plan does not unlock the per-app metrics surface. Free
        plan — Hobby or above required. The gate runs BEFORE
        \`loadApp\` so a Free customer probing a slug never gets a
        404 (slug-leak guard).
        `,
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
   * Per-app wake timeline (JSON mirror of the dashboard page).
   * Wire-friendly mirror of the dashboard's per-app wake-timeline
   * HTML page (`/dashboard/apps/{slug}/wake-timeline`).
   * The HTML page keeps its pre-rendered HTML chips; this endpoint
   * emits the same data as JSON so a separate frontend agent can
   * render without re-parsing HTML.
   *
   * Legacy requests select 100 recent candidates before time filtering, joined
   * against the events table's `wake.boot_started` rows for the
   * per-row telemetry (Trigger, QueuedCount, ConcurrencyAtAdmit,
   * AtCapacity, ReadyInMS). The aggregation math is shared with
   * the HTML page:
   *
   * - 24h cutoff descending-break: the moment a row's
   * `started_at` falls before the trailing-24h instant, the
   * loop breaks (no further iteration). Older
   * rows with no `started_at` are not eligible for the break
   * (always in scope).
   * - Two-denominator rule for `at_capacity_pct`: numerator is
   * the count of rows where the events join succeeded AND
   * the at_capacity flag is true; denominator is the count
   * of rows where the events join succeeded
   * (`wake_count_with_meta`). Older rows contribute
   * to `wake_count_24h` but not the denominator — same
   * posture as the HTML page.
   *
   * Opt-in keyset_v1 filters app and inclusive since/until before limiting
   * and seeking in descending (started_at, instance ID) order. Missing
   * start times are excluded. Bounds normalize to PostgreSQL microseconds;
   * default until resolves once to now and must not be in the future.
   * since must precede until. Repeat the original bounds/limit on every
   * page. Boot and completion metadata are app-scoped. Source failures
   * return errors, not successful empty/partial results. Page metadata
   * echoes selection and cursor; counts/histograms describe this page
   * only. Complete marks the end of this live retained read, not complete
   * capture or a snapshot. Inserts, retention and metadata can affect pages.
   *
   * Plan-gated Hobby+ (mirror of /v1/apps/{slug}/metrics —
   * same `code` so a downgrade between the two endpoints flips
   * both at once).
   *
   * @returns AppWakeTimelineResponse The wake-timeline snapshot.
   * @throws ApiError
   */
  public static getAppWakeTimeline({
    slug,
    since,
    until,
    pagination,
    limit = 20,
    cursor,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Inclusive RFC3339 lower bound; defaults to 24 hours before until.
     */
    since?: string,
    /**
     * Inclusive RFC3339 upper bound; defaults to now.
     */
    until?: string,
    /**
     * Opt in to window-first keyset paging. Legacy reads select 100 recent instance candidates before time filtering.
     */
    pagination?: 'keyset_v1',
    /**
     * Page size in keyset_v1 mode only; legacy requests ignore this parameter.
     */
    limit?: number,
    /**
     * Opaque page.next_cursor. Repeat original normalized since/until and limit with keyset_v1. Bound to account and immutable app; grants no authority.
     */
    cursor?: string,
  }): CancelablePromise<AppWakeTimelineResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/wake-timeline',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
        'until': until,
        'pagination': pagination,
        'limit': limit,
        'cursor': cursor,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        402: `Plan does not unlock the per-app wake-timeline. Free plan —
        Hobby or above required. Same code as /v1/apps/{slug}/metrics
        (plan_per_app_metrics_not_allowed) so a single downgrade
        flips both endpoints at once.
        `,
        404: `code: not_found`,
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
   * Per-app billing usage summary (trailing 30d by default).
   * Customer-facing billing rollup for one app over a caller-
   * supplied window (default: trailing 30d, clamped at 90d upper
   * bound). Plan-gated Hobby+ — Free gets 402
   * `plan_app_usage_summary_not_allowed`.
   *
   * Window resolution: `since` and `until` are RFC3339 timestamps.
   * Both default to UTC midnight snaps; `until` defaults to
   * `now` snapped down, `since` defaults to `until - 30d`. The
   * handler clamps `since` to `until - 90d` so a customer cannot
   * unbounded-scan `usage_minutes` (retention is 30d; the
   * 90d ceiling is a forward-compatibility ceiling for when
   * `usage_daily` lands).
   *
   * Overage computation: `overage_gb_hours = max(0, gb_hours -
   * plan_included_gb_hours)`. The included band is echoed from
   * `acct.Plan.PlanIncludedGBHours`; the overage figure is the
   * integer-rounded float the Stripe pusher bills at $0.05/GB-h.
   *
   * Source: `usage_minutes` today (after the 30d retention cap).
   * `usage_daily` / `mixed` land with the trail-period reader
   * follow-up — same wire shape, no migration needed.
   *
   * @returns AppUsageSummaryResponse The usage summary.
   * @throws ApiError
   */
  public static getAppUsage({
    slug,
    since,
    until,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * RFC3339 lower bound. Default: `until - 30d`.
     */
    since?: string,
    /**
     * RFC3339 upper bound. Default: `now()` snapped to UTC midnight.
     */
    until?: string,
  }): CancelablePromise<AppUsageSummaryResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/usage',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
        'until': until,
      },
      errors: {
        400: `Invalid window — \`since\`/\`until\` not RFC3339, or \`since\`
        later than \`until\`.
        `,
        401: `code: unauthorized`,
        402: `Plan does not unlock the per-app usage summary. Free
        plan — Hobby or above required. Same posture as the
        other per-app observability surfaces; the gate runs
        BEFORE \`loadApp\` so a Free customer probing a slug
        never gets a 404 (slug-leak guard).
        `,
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
   * Aggregated historical request analytics.
   * Returns an aggregate request overview for one app: total requests,
   * errors, cold boots, weighted p50/p95/p99 latency, and the top
   * route/method combinations, or a bounded top-N grouping by country,
   * referrer host, client family, status, or stable API consumer identity. This is the customer analytics surface;
   * request identifiers and trace payloads remain on the debugger routes.
   *
   * `since` accepts a duration such as `24h` or `7d` and defaults to
   * `24h`. The effective window is clamped to the plan's
   * `DebugTelemetryRetentionDays` (Hobby 3d, Pro 7d, Scale 14d).
   * `window_clamped` tells callers when the requested lookback was wider
   * than the retained telemetry. The response contains at most 50 route
   * rows; `routes_truncated` indicates that more routes matched.
   *
   * Counts and percentiles include the recorder's collapsed row `count`,
   * so the result represents original requests rather than stored rows.
   * Route groups also include cold-request p95 and platform-runner guest
   * execution wall-time percentiles when available, p95 time from
   * `wake.boot_started` to `wake.boot_completed` for correlated route wakes,
   * plus bounded sampled dependency span timings for platform-classified dependencies. The
   * dependency values are not complete call counts; `dependencies_truncated`
   * marks row or cardinality caps. CPU time and route memory peaks are not
   * inferred from these fields.
   * Grouped results contain at most 50 groups plus `__other__`. Consumer
   * grouping uses the stable consumer UUID and reports anonymous traffic
   * as `__anonymous__`. Only a normalized User-Agent family, hostname-only
   * referrer, and country code are stored; no IP, cookie, script, raw
   * User-Agent, or full URL is used.
   * The endpoint is read-only, IDOR-safe, and plan-gated by
   * `DebugTelemetryEnabled`.
   *
   * @returns RequestAnalyticsResponse Aggregated request analytics.
   * @throws ApiError
   */
  public static getAppRequestAnalytics({
    slug,
    since = '24h',
    until,
    groupBy = 'route',
    status,
    country,
    consumerId,
    compare,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Lookback duration (`24h`, `3d`, `7d`) or RFC3339 start timestamp. Defaults to `24h` and is retention-clamped.
     */
    since?: string,
    /**
     * Optional RFC3339 upper-bound timestamp for the historical window. It must be within the plan's telemetry retention, counted back from now.
     */
    until?: string,
    /**
     * Bounded top-N grouping dimension. Defaults to route. `status_class` groups by the class of the HTTP status (`2xx`, `4xx`, `5xx`).
     */
    groupBy?: 'route' | 'country' | 'referrer_host' | 'ua_family' | 'status' | 'status_class' | 'consumer_id',
    /**
     * Keep only requests answered with this HTTP status code (`404`) or class (`4xx`, `5xx`). Requires group_by route (the default), status or status_class. Totals, groups and routes then count only those requests; sampled measures, dependencies, costs and deployment detail are left out and named in `omitted`. Counts come from the analytics rollups; a window they do not cover is rejected.
     */
    status?: string,
    /**
     * Keep only requests from this two-letter country code (`US`), or `__unknown__` for requests without one. Totals and the one returned group then count only those requests, and `group_by` defaults to country. Cannot be combined with `consumer_id`, `status` or another `group_by`. Sampled measures are left out. A window the analytics rollups do not cover is rejected.
     */
    country?: string,
    /**
     * Keep only requests of this API consumer (its UUID), or `__anonymous__` for requests without one. It works as `country` does, with `group_by` defaulting to consumer_id.
     */
    consumerId?: string,
    /**
     * `previous` adds the window of the same length just before this one: its totals in `previous` and each group's counts in `groups[].previous`. Read from the analytics rollups with the same `group_by` and `status`. When that window starts before the plan's retention or the rollups do not cover it, `previous` is absent and `omitted` names `previous_period`.
     */
    compare?: 'previous',
  }): CancelablePromise<RequestAnalyticsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/analytics',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
        'until': until,
        'group_by': groupBy,
        'status': status,
        'country': country,
        'consumer_id': consumerId,
        'compare': compare,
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
   * Observed customer usage by route and deployment.
   * Returns retained route usage for one immutable deployment owned by the
   * app. Consumer and platform-tenant identities come from request-time
   * telemetry; current consumer-to-tenant links are never used to infer
   * historical attribution. Identity ownership is checked against the app
   * and account. Revoked customers remain part of historical observations.
   *
   * Counts include collapsed row weights. The top 200 route/method rows
   * each contain at most 20 identity groups, ordered by observed requests.
   * Distinct consumer and tenant counts precede these caps and overlap;
   * do not add them together. Omitted customer requests and truncation flags
   * remain explicit. Anonymous and unresolved identities are separate.
   * Observation timestamps may represent minute buckets.
   *
   * Coverage is always observed_only: disabled recording, sampling, dropped
   * events and expired telemetry prevent proof of complete customer exposure
   * or that an unobserved route is unused. Route usage does not establish
   * which clients will break. No customer names, external references,
   * credentials, payloads, query strings or request identifiers are returned.
   * This read uses the normal read scopes and DebugTelemetryEnabled plan gate.
   *
   * @returns RouteCustomerUsageResponse Observed route customer exposure for the selected deployment.
   * @throws ApiError
   */
  public static getAppRouteCustomerUsage({
    slug,
    deploymentId,
    since = '24h',
    until,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Immutable deployment UUID owned by this app; missing or foreign deployments return 404.
     */
    deploymentId: string,
    /**
     * Positive lookback duration or RFC3339 start timestamp; clamped to current plan retention.
     */
    since?: string,
    /**
     * Exclusive upper bound, default now; must be within current retained telemetry and not in the future.
     */
    until?: string,
  }): CancelablePromise<RouteCustomerUsageResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/analytics/route-customers',
      path: {
        'slug': slug,
      },
      query: {
        'deployment_id': deploymentId,
        'since': since,
        'until': until,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Which routes the app's memory and CPU peaks come from.
   * Joins each instance's per-minute memory and CPU with the routes that
   * instance served in the same minutes. A memory peak is a minute whose
   * memory rose by at least high_memory_rise_mb above where it started, or
   * above where the instance's previous minute ended when that is lower; a
   * CPU peak is a minute whose busiest second reached 80% of the CPU limit.
   * For each route the response gives the share of peaks it was in flight
   * for, how often it ran at all, and the p95 peak in minutes with and
   * without it. This is a correlation over minutes, not a per-request
   * measurement: a route that runs in every minute shares every peak.
   * Available only where route resource peaks are enabled for the account.
   *
   * @returns RouteResourcesResponse Route attribution of the app's memory and CPU peaks.
   * @throws ApiError
   */
  public static getAppRouteResources({
    slug,
    since = '24h',
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Lookback duration, at least 1m and at most 336h.
     */
    since?: string,
  }): CancelablePromise<RouteResourcesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/analytics/route-resources',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * Apply the suggested route split.
   * Moves one heavy route to its own app. The body repeats the split the
   * route-resources read suggested; Gregale recomputes it over the same
   * window and answers route_split_changed when it moved. It then creates
   * the route's app from the app's live build with its variables, secrets
   * and runtime and security settings, and in the background routes the
   * path to it with an edge rule once it is live and, for a memory split,
   * sizes the app down. A split that fails before traffic moves deletes
   * the route's app and ends rolled_back. The route's app gets its own
   * Postgres and bucket bindings like the app's; a binding still being
   * set up or rotated refuses the split until it is ready. Apps in a
   * project, previews, apps with app-wide (@app)
   * edge rules, apps with a static egress IP, and apps with a route,
   * rewrite, redirect, respond, async or throttle rule whose path may
   * overlap the route are refused with route_split_unsupported. The
   * route's app is reachable only through the app: its own hostnames get
   * an ip rule that denies every request, so the account must be able to
   * create ip rules.
   * Available only where route resource peaks are enabled for the
   * account.
   *
   * @returns RouteSplit The split started; follow its phase.
   * @throws ApiError
   */
  public static createAppRouteSplit({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateRouteSplitRequest,
  }): CancelablePromise<RouteSplit> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/route-splits',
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
        409: `The suggestion changed (route_split_changed), a split is in flight (route_split_in_flight), or the app has no live build.`,
        422: `code: validation_failed | env_var_invalid_key`,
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
   * The app's route splits, newest first.
   * @returns RouteSplitsResponse The app's route splits.
   * @throws ApiError
   */
  public static listAppRouteSplits({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<RouteSplitsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-splits',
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * One route split.
   * @returns RouteSplit The split.
   * @throws ApiError
   */
  public static getAppRouteSplit({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The route split's ID.
     */
    id: string,
  }): CancelablePromise<RouteSplit> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-splits/{id}',
      path: {
        'slug': slug,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Reverse a finished route split.
   * Gives the app its previous size back, removes the split's edge rules
   * and deletes the route's app. While instances of the smaller size still
   * run, they are replaced first and the split is returned done with
   * undo_requested_at set; the route stays on its own app until then, and
   * the undo finishes on its own. A split that is still in flight is
   * refused with route_split_in_flight; a rolled-back or undone split is
   * returned as it is.
   *
   * @returns RouteSplit The undone split, or the done split whose undo is under way (undo_requested_at).
   * @throws ApiError
   */
  public static undoAppRouteSplit({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The route split's ID.
     */
    id: string,
  }): CancelablePromise<RouteSplit> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/route-splits/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The split is still in flight (route_split_in_flight).`,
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
   * Rank routes by requests over the latency budget.
   * Surveys named production routes in the personal or active workspace
   * for up to six hours. The ranking counts represented requests, including
   * weighted telemetry aggregates. Aggregate latencies use bucket upper
   * bounds. Each app contributes up to 5,000 of its newest retained
   * aggregates and the workspace contributes up to 50,000. Returns up to 25
   * routes by approximate breach count. Shared wakes are counted once per
   * route among requests that exceeded the budget and waited on that wake.
   * Regression impact compares the last two settled 24-hour windows from
   * hourly rollups. Routes are ranked by the minimum estimated increase
   * in over-budget requests after adjusting for traffic volume.
   *
   * @returns SlowRoutesResponse Slow routes with sample coverage or a settled regression impact ranking.
   * @throws ApiError
   */
  public static getSlowRoutes({
    view = 'recent',
    since,
    until,
    budgetMs = 500,
    org,
    project,
  }: {
    /**
     * Select recent sampled breaches or regression impact from settled rollups.
     */
    view?: 'recent' | 'regression_impact',
    /**
     * Lookback duration or RFC3339 start timestamp for the recent view. Defaults to 6h.
     */
    since?: string,
    /**
     * Exclusive end time for the recent view. Defaults to the current server time.
     */
    until?: string,
    /**
     * End-to-end latency budget in milliseconds.
     */
    budgetMs?: number,
    /**
     * Workspace slug for the slow-route report. X-Active-Org takes precedence when present.
     */
    org?: string,
    /**
     * Limit the report to one project slug, or _standalone for apps outside projects.
     */
    project?: string,
  }): CancelablePromise<SlowRoutesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/analytics/slow-routes',
      query: {
        'view': view,
        'since': since,
        'until': until,
        'budget_ms': budgetMs,
        'org': org,
        'project': project,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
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
   * Hourly latency and traffic by execution path for a route.
   * Returns up to seven days of settled UTC hours within plan retention
   * and compares the latest 24 hours with the previous 24 hours. Histogram
   * percentiles interpolate within buckets. Budget counts are bounded when
   * the selected budget falls inside a bucket. Path coverage is reconciled
   * with ordinary route rollups, and the 24-hour windows also report
   * the platform's telemetry coverage when it can be verified.
   *
   * @returns ExecutionPathHistoryResponse Hourly execution-path trends and two equal comparison windows.
   * @throws ApiError
   */
  public static getAppExecutionPathHistory({
    slug,
    route,
    method,
    until,
    budgetMs = 500,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Exact analytics route label.
     */
    route: string,
    /**
     * Exact HTTP method.
     */
    method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'HEAD' | 'OPTIONS' | 'OTHER',
    /**
     * Settled UTC hour ending the comparison. Defaults to the latest settled hour.
     */
    until?: string,
    /**
     * Latency budget in milliseconds the execution-path history counts breaches against.
     */
    budgetMs?: number,
  }): CancelablePromise<ExecutionPathHistoryResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/analytics/execution-path-history',
      path: {
        'slug': slug,
      },
      query: {
        'route': route,
        'method': method,
        'until': until,
        'budget_ms': budgetMs,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Latency by request execution path.
   * Summarizes retained, ordinary requests over the selected half-open window,
   * limited to six hours and the newest 50,000 stored aggregates. Counts and
   * percentiles weight each aggregate by its number of requests. Aggregated
   * latency values use bucket upper bounds, including for budget comparisons.
   * Older requests lacking execution evidence are counted as unknown. Observed
   * wakes are distinct wake IDs shared by requests that waited for them.
   *
   * @returns RequestExecutionPathsResponse Execution paths in the retained request window.
   * @throws ApiError
   */
  public static getAppRequestExecutionPaths({
    slug,
    since,
    until,
    route,
    method,
    deploymentId,
    matchedMinute,
    budgetMs = 500,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Lookback duration or RFC3339 start timestamp.
     */
    since?: string,
    /**
     * Exclusive end timestamp. Defaults to the current server time.
     */
    until?: string,
    /**
     * Exact analytics route label. Requires method.
     */
    route?: string,
    /**
     * Exact HTTP method. Requires route.
     */
    method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'HEAD' | 'OPTIONS' | 'OTHER',
    /**
     * Limit retained requests to this deployment UUID within the app.
     */
    deploymentId?: string,
    /**
     * Limit the exact route, method, and deployment to these whole UTC minutes within the window.
     */
    matchedMinute?: Array<string>,
    /**
     * Latency budget in milliseconds the execution paths count breaches against.
     */
    budgetMs?: number,
  }): CancelablePromise<RequestExecutionPathsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/analytics/execution-paths',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
        'until': until,
        'route': route,
        'method': method,
        'deployment_id': deploymentId,
        'matched_minute': matchedMinute,
        'budget_ms': budgetMs,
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
   * Request analytics time series.
   * Returns zero-filled UTC buckets for customer request analytics.
   * Each bucket contains request and error counts, error rate, cold boots,
   * and weighted p50/p95/p99 latency. The window is half-open [since, until)
   * and is clamped to the plan's DebugTelemetryRetentionDays.
   *
   * `since` accepts a duration such as `24h` or `7d`, or an RFC3339 start
   * timestamp. `until` is an optional RFC3339 exclusive upper bound and
   * defaults to now. The endpoint is read-only, IDOR-safe, and plan-gated
   * by `DebugTelemetryEnabled`.
   * Set `group_by` to country, referrer_host, ua_family, status, status_class
   * (`2xx`, `5xx`) or consumer_id to receive zero-filled series for the top 50 groups plus `__other__`.
   *
   * @returns RequestAnalyticsTimeseriesResponse Zero-filled hourly request analytics buckets.
   * @throws ApiError
   */
  public static getAppRequestAnalyticsTimeseries({
    slug,
    bucket = '1h',
    since = '24h',
    until,
    route,
    method,
    groupBy,
    status,
    country,
    consumerId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Request 5m for an ungrouped window of at most six hours within minute retention. Otherwise the server returns 1h.
     */
    bucket?: '1h' | '5m',
    /**
     * Lookback duration or RFC3339 start timestamp. Defaults to `24h`.
     */
    since?: string,
    /**
     * Exclusive end timestamp; omitted means current server time. It must be within the plan's telemetry retention, counted back from now.
     */
    until?: string,
    /**
     * Exact bounded route label to drill into (for example `GET /users/{id}`). Must be provided together with `method`; omitted means all routes.
     */
    route?: string,
    /**
     * Exact HTTP method for the selected route. Must be provided together with `route`; omitted means all methods.
     */
    method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'HEAD' | 'OPTIONS' | 'OTHER',
    /**
     * Return grouped series for the selected dimension. Omitted preserves the app-wide points shape; route/method filters require group_by=route or omission.
     */
    groupBy?: 'route' | 'country' | 'referrer_host' | 'ua_family' | 'status' | 'status_class' | 'consumer_id',
    /**
     * Keep only requests answered with this HTTP status code (`404`) or class (`4xx`, `5xx`). Requires group_by route, status or status_class, or omission. Counts come from the analytics rollups; a window they do not cover is rejected.
     */
    status?: string,
    /**
     * Series of one two-letter country code (`US`), or `__unknown__`. The answer has `points` and `window_totals`. Cannot be combined with `consumer_id`, `route`, `method`, `status` or another `group_by`. A window the analytics rollups do not cover is rejected.
     */
    country?: string,
    /**
     * Series of one API consumer (its UUID), or `__anonymous__`, with the same limits as `country`.
     */
    consumerId?: string,
  }): CancelablePromise<RequestAnalyticsTimeseriesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/analytics/timeseries',
      path: {
        'slug': slug,
      },
      query: {
        'bucket': bucket,
        'since': since,
        'until': until,
        'route': route,
        'method': method,
        'group_by': groupBy,
        'status': status,
        'country': country,
        'consumer_id': consumerId,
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
   * List exact gateway-observed request audit records (opt-in)
   * Requires an MFA session or an authorized API key. Records are one per
   * completed request, not collapsed debugger buckets. Only gateway-verified
   * consumer and platform-tenant IDs are included. Application user,
   * business action and internal/outbound dependency calls are not inferred.
   * The trusted public-gateway source IP is included when available.
   * The default window is 24 hours; at most 31 days may be
   * queried at once. Undeclared route candidates can contain literal path
   * segments; enable collection only after reviewing this privacy tradeoff.
   * Exact records are removed after 30 days. The bounded list has no
   * cursor export yet and is not a compliance/WORM archive.
   *
   * @returns RequestAuditListResponse Bounded exact request evidence, newest first.
   * @throws ApiError
   */
  public static getAppRequestAudit({
    slug,
    since,
    until,
    limit = 100,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Inclusive UTC start of the audit window.
     */
    since?: string,
    /**
     * Exclusive UTC end of the audit window.
     */
    until?: string,
    /**
     * Maximum newest records to return.
     */
    limit?: number,
  }): CancelablePromise<RequestAuditListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/audit/requests',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
        'until': until,
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Per-app streaming classification probe.
   * Returns the streaming-status enum (one of `streaming`,
   * `accept-json-downgrade`, `flag-disabled`, `plan-disallows`,
   * `operator-disabled`, `upgrade-bypass`) the gateway handler
   * would stamp on the `Streaming-Status` response header for a
   * representative request to this app, plus the effective
   * response-body cap (in bytes) and the per-gate flags.
   *
   * With no query parameters the probe is a pure read against the
   * API cache (the per-account `Plan` and the per-app
   * `streaming_enabled` flag). Supplying `host`, `path`, and `method`
   * together performs a bounded loopback read of the gateway's compiled
   * kind=limit rules and reports a matching streaming response cap with
   * `cap_kind="endpoint-rule"`. If the gateway is unavailable or no rule
   * matches, the response falls back to the plan cap.
   *
   * The operator opt-in (`FAAS_GATEWAY_STREAMING` env) remains
   * gateway-side state, so the canonical signal is the
   * `Streaming-Status` response header on a real request, not this probe.
   * A customer evaluating "will my next request stream?" must
   * consider the operator-side flag separately.
   *
   * `status=plan-disallows` means the customer's plan tier
   * forbids `streaming_enabled=true`; the CreateApp gate
   * already returns 403 `CodePlanStreamingNotAllowed` so this
   * row should be unreachable from a properly-validated app,
   * but the probe still reflects the persisted state for
   * audits and pinned-SDK migrations.
   *
   * @returns AppStreamingStatus The streaming classification for the app.
   * @throws ApiError
   */
  public static getAppStreamingCap({
    slug,
    host,
    path,
    method,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Request host to resolve a per-edge-rule cap. Supply together
     * with `path` and `method`; omit all three for the plan-level cap.
     *
     */
    host?: string,
    /**
     * Request path to resolve against kind=limit rules.
     */
    path?: string,
    /**
     * HTTP method to resolve against kind=limit rules.
     */
    method?: string,
  }): CancelablePromise<AppStreamingStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/streaming-cap',
      path: {
        'slug': slug,
      },
      query: {
        'host': host,
        'path': path,
        'method': method,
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
   * Per-app customer-facing SLO panel.
   * Closed-set windowed SLO panel for one app — the
   * customer-facing equivalent of AWS CloudWatch
   * per-function / GCP Cloud Run per-service. Distinct from
   * `GET /v1/apps/{slug}/metrics` which
   * is the 5m-window dashboard panel. The /slo surface is the
   * "yesterday's SLO" / "this week's SLO" summary, with the
   * customer-facing SLO signals co-located with the
   * billing-derivable `instance_hours` / `gb_hours` fields.
   *
   * The `window` parameter is a closed vocabulary, a strict
   * subset of the /metrics range vocabulary:
   *
   * `1h` | `24h` (default) | `7d`
   *
   * `wake_queue_p95_ms` is null and `wake_queue_sample_status` is
   * `unavailable` while the wake-queue histogram lacks tenant labels. On
   * Prometheus failure the endpoint returns 200 with zeroed
   * fields and `source: "degraded: <reason>"`, matching the
   * public status page contract. When Postgres is down but
   * the PromQL pass succeeded, only `instance_hours` /
   * `gb_hours` are zeroed and `source` is
   * `"degraded: postgres unavailable"`.
   *
   * This is a Hobby+ per-app observability surface. Free
   * accounts receive 402 before the app slug is resolved.
   *
   * @returns AppSLOResponse The SLO panel.
   * @throws ApiError
   */
  public static getAppSlo({
    slug,
    window = '24h',
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Window for the per-app SLO panel. Default `24h`.
     */
    window?: '1h' | '24h' | '7d',
  }): CancelablePromise<AppSLOResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/slo',
      path: {
        'slug': slug,
      },
      query: {
        'window': window,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_per_app_metrics_not_allowed — the account plan does not include per-app metrics or wake narratives; upgrade to Hobby or above.`,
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
   * Ingest OTLP JSON exception events
   * Accepts bounded OTLP trace exception events or exception log records using a deployment-bound issue token. Unrelated telemetry is ignored. Deterministic event IDs permit safe retry after partial delivery. Protobuf encoding is not supported.
   * @returns any Exceptions accepted, including exact retries. Partial success reports permanently rejected logs or spans.
   * @throws ApiError
   */
  public static ingestIssueOtlp({
    slug,
    signal,
    requestBody,
  }: {
    /**
     * Application slug owning the issue reporting scope.
     */
    slug: string,
    /**
     * OTLP JSON signal, either traces or logs.
     */
    signal: 'traces' | 'logs',
    requestBody: Record<string, any>,
  }): CancelablePromise<{
    partialSuccess?: {
      /**
       * Decimal count of rejected log records.
       */
      rejectedLogRecords?: string;
      /**
       * Decimal count of rejected spans.
       */
      rejectedSpans?: string;
      errorMessage?: string;
    };
  }> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/issue-events/otlp/{signal}',
      path: {
        'slug': slug,
        'signal': signal,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        404: `code: not_found`,
        409: `code: conflict`,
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
   * Capture an exception using a deployment-bound issue ingest token.
   * @returns IssueEventResponse Occurrence accepted or exact retry acknowledged.
   * @throws ApiError
   */
  public static ingestIssueEvent({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: IssueEvent,
  }): CancelablePromise<IssueEventResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/issue-events',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `code: conflict`,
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
   * Read native new-issue and regression alert filters.
   * Unconfigured apps return revision zero, all environments and zero cooldown.
   * @returns IssueLifecycleAlertPolicy Current lifecycle alert policy.
   * @throws ApiError
   */
  public static getIssueLifecycleAlertPolicy({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<IssueLifecycleAlertPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/issue-lifecycle-alert-policy',
      path: {
        'slug': slug,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Replace native new-issue and regression alert filters.
   * Requires deploy-write and session MFA. Empty environments means all exact environments. The cooldown is shared across created/regressed native Slack alerts per canonical issue, across channels and teams. Zero disables throttling. Only queue admission consumes it; missing routes, capacity failures and previews do not. Edits preserve receipts and affect future events only; queued messages are unchanged. Merge uses the latest member receipt. No events are replayed. Lifecycle audit webhooks, impact/frequency alerts, reminders and tracker notifications retain their independent policies. Stale revisions return 409.
   * @returns IssueLifecycleAlertPolicy Updated policy; identical writes preserve its revision.
   * @throws ApiError
   */
  public static setIssueLifecycleAlertPolicy({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: UpdateIssueLifecycleAlertPolicyRequest,
  }): CancelablePromise<IssueLifecycleAlertPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/issue-lifecycle-alert-policy',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `Lifecycle alert policy revision changed.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Preview a draft lifecycle alert filter without sending.
   * Requires app read access and Issues entitlement. Evaluates the supplied draft's environment filter and shared cooldown for a hypothetical created/regressed event, resolving merged aliases. Reads one database snapshot and returns the saved policy revision at that snapshot. Does not save, reserve cooldown, mutate lifecycle or contact Slack. Allowed means this policy permits the event; actual delivery separately applies native event subscription, ignore/response state, eligible routing, capacity and sender gates.
   * @returns IssueLifecycleAlertPreview Draft policy eligibility at the preview snapshot.
   * @throws ApiError
   */
  public static previewIssueLifecycleAlert({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: PreviewIssueLifecycleAlertRequest,
  }): CancelablePromise<IssueLifecycleAlertPreview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/issue-lifecycle-alert-policy/preview',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Read application issue event-compound rules.
   * @returns IssueCompoundAlertPolicy Current compound policy; an unconfigured app has revision zero and no AND rules.
   * @throws ApiError
   */
  public static getIssueCompoundAlertPolicy({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<IssueCompoundAlertPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/issue-compound-alert-policy',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Replace application issue event-compound rules.
   * Replaces up to ten named AND rules using expected_revision. Both event count and verified distinct customer count must meet their thresholds in the same (now-window, now] retained-event window, optionally scoped to one environment. Active ignores and snoozes suppress admission. Only a new accepted capture inside the window triggers evaluation; retries, configuration changes and expiry alone do not notify. Cooldowns are per rule and canonical issue, survive enable toggles, and reset for changed conditions or timing. Activity, webhook issue.compound_threshold_reached and native Slack admission commit with the capture. Delivery requires an enabled subscription or eligible team destination. Frequency and fixed-window customer-impact policies remain independent.
   * @returns IssueCompoundAlertPolicy Saved compound AND rules and their resulting revision.
   * @throws ApiError
   */
  public static setIssueCompoundAlertPolicy({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: UpdateIssueCompoundAlertPolicyRequest,
  }): CancelablePromise<IssueCompoundAlertPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/issue-compound-alert-policy',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `Compound rules changed since the supplied revision; reload and review before retrying.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Preview an unsaved compound alert rule against retained issue evidence.
   * Evaluates every draft predicate in one read-only snapshot and resolves merged aliases. Reports current retained counts and cooldown eligibility without a hypothetical new capture, saving, queue admission, receipt mutation or Slack requests. Allowed means rule eligibility only; routing, subscriptions and queue/sender checks still govern delivery.
   * @returns IssueCompoundAlertPreview Draft rule conditions at the observation time.
   * @throws ApiError
   */
  public static previewIssueCompoundAlert({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: PreviewIssueCompoundAlertRequest,
  }): CancelablePromise<IssueCompoundAlertPreview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/issue-compound-alert-policy/preview',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Read application issue event-frequency rules.
   * @returns IssueFrequencyAlertPolicy Current policy. Unconfigured apps return revision zero and no rules.
   * @throws ApiError
   */
  public static getIssueFrequencyAlertPolicy({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<IssueFrequencyAlertPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/issue-frequency-alert-policy',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Replace application issue event-frequency rules.
   * Requires the current revision (zero initially). Replaces up to ten named rules; an empty array removes all rules. Stale writes return 409. Counts retained accepted occurrences per canonical issue in (now-window, now]. Only a new capture inside the window evaluates a rule. At or above threshold, the first eligible capture after cooldown alerts again. Active ignore periods suppress alerts while collection continues. Configuration edits do not send notifications. Changing a rule's environment, threshold, window or cooldown starts a fresh cycle on the next capture; unchanged rules and disable/re-enable retain cooldowns. Webhook event is issue.frequency_threshold_reached. This policy does not alter customer-impact alerts.
   * @returns IssueFrequencyAlertPolicy Updated policy.
   * @throws ApiError
   */
  public static setIssueFrequencyAlertPolicy({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: UpdateIssueFrequencyAlertPolicyRequest,
  }): CancelablePromise<IssueFrequencyAlertPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/issue-frequency-alert-policy',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `Policy revision changed. Read the current policy and retry.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Read the app's customer-impact alert policy.
   * Returns the threshold for verified distinct customers in a rolling 24-hour window. A zero threshold disables the policy.
   * @returns IssueImpactAlertPolicy The current policy; disabled apps report minimum_customers as zero.
   * @throws ApiError
   */
  public static getIssueImpactAlertPolicy({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<IssueImpactAlertPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/issue-impact-alert-policy',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Configure or disable customer-impact alerts for an app.
   * Setting minimum_customers to zero disables the policy. Policy changes apply prospectively; they do not backfill alerts for issues already above the threshold.
   * @returns IssueImpactAlertPolicy The updated policy.
   * @throws ApiError
   */
  public static setIssueImpactAlertPolicy({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: UpdateIssueImpactAlertPolicyRequest,
  }): CancelablePromise<IssueImpactAlertPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/issue-impact-alert-policy',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Read the app's automatic issue ownership rules.
   * Rules are ordered and only apply when Gregale creates a new issue group. Every populated matcher on a rule must match; route prefixes respect path-segment boundaries.
   * @returns IssueOwnershipRules The current ordered policy; apps without rules return an empty list.
   * @throws ApiError
   */
  public static getIssueOwnershipRules({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<IssueOwnershipRules> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/issue-ownership-rules',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Replace the app's automatic issue ownership rules.
   * Replaces the complete ordered policy and applies prospectively to new issue groups. Existing assignments are unchanged, and later manual assignments remain authoritative. Each target must be the app owner or an active organization member.
   * @returns IssueOwnershipRules The updated ordered policy.
   * @throws ApiError
   */
  public static setIssueOwnershipRules({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: IssueOwnershipRules,
  }): CancelablePromise<IssueOwnershipRules> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/issue-ownership-rules',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Publish immutable deployment-local source-map artifacts.
   * Requires deploy-write permission and session MFA. Source contents and extensions are discarded. Matching canonical manifests are idempotent; a different manifest for the deployment conflicts, including after retirement.
   * @returns IssueSourceMapsMetadata Artifact readiness and immutable identity.
   * @throws ApiError
   */
  public static publishIssueSourceMaps({
    slug,
    deploymentId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Deployment UUID whose source-map publication is being managed.
     */
    deploymentId: string,
    requestBody: PublishIssueSourceMapsRequest,
  }): CancelablePromise<IssueSourceMapsMetadata> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/deployments/{deployment_id}/issue-source-maps',
      path: {
        'slug': slug,
        'deployment_id': deploymentId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `Immutable manifest conflict or active artifact quota exceeded.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Inspect deployment source-map readiness without downloading mapping artifacts.
   * @returns IssueSourceMapsMetadata Read-only artifact metadata.
   * @throws ApiError
   */
  public static getIssueSourceMaps({
    slug,
    deploymentId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Deployment UUID whose source-map publication is being managed.
     */
    deploymentId: string,
  }): CancelablePromise<IssueSourceMapsMetadata> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployments/{deployment_id}/issue-source-maps',
      path: {
        'slug': slug,
        'deployment_id': deploymentId,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Retire mapping blobs while preserving their immutable deployment identity.
   * Requires deploy-write permission and session MFA. New symbolicated captures require the same manifest to be restored; retained exact event retries remain idempotent.
   * @returns IssueSourceMapsMetadata Retired metadata, including the preserved manifest digest.
   * @throws ApiError
   */
  public static retireIssueSourceMaps({
    slug,
    deploymentId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Deployment UUID whose source-map publication is being managed.
     */
    deploymentId: string,
  }): CancelablePromise<IssueSourceMapsMetadata> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/deployments/{deployment_id}/issue-source-maps',
      path: {
        'slug': slug,
        'deployment_id': deploymentId,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * List the app's shared named issue inbox filters.
   * @returns ListIssueSavedViewsResponse Up to 20 shared saved views, ordered by name and key.
   * @throws ApiError
   */
  public static listIssueSavedViews({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ListIssueSavedViewsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/issue-saved-views',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Read the latest shared view definition.
   * @returns IssueSavedView Named filters; me remains relative to the eventual authenticated reader.
   * @throws ApiError
   */
  public static getIssueSavedView({
    slug,
    viewKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stable key of the shared issue query to read, replace or delete.
     */
    viewKey: string,
  }): CancelablePromise<IssueSavedView> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/issue-saved-views/{view_key}',
      path: {
        'slug': slug,
        'view_key': viewKey,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Save or replace a shared named issue inbox view.
   * Requires deploy-write permission and session MFA. Existing keys replace their definition; new keys consume the 20-view app quota. Filters are bounded known fields, not executable queries. UUID assignees must be currently eligible app owners or active organization members. Views confer no additional read permission.
   * @returns IssueSavedView Saved definition and editor metadata.
   * @throws ApiError
   */
  public static putIssueSavedView({
    slug,
    viewKey,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stable key of the shared issue query to read, replace or delete.
     */
    viewKey: string,
    requestBody: PutIssueSavedViewRequest,
  }): CancelablePromise<IssueSavedView> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/issue-saved-views/{view_key}',
      path: {
        'slug': slug,
        'view_key': viewKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `Shared view quota reached.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Delete a shared view without changing any issues.
   * Requires deploy-write permission and session MFA.
   * @returns void
   * @throws ApiError
   */
  public static deleteIssueSavedView({
    slug,
    viewKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stable key of the shared issue query to read, replace or delete.
     */
    viewKey: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/issue-saved-views/{view_key}',
      path: {
        'slug': slug,
        'view_key': viewKey,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * List app-scoped teams and their members.
   * @returns ListIssueTeamsResponse Up to 20 teams, ordered by name and key.
   * @throws ApiError
   */
  public static listIssueTeams({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ListIssueTeamsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/issue-teams',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Get a team by its stable key.
   * @returns IssueTeam Team identity, name, member roster and editor metadata.
   * @throws ApiError
   */
  public static getIssueTeam({
    slug,
    teamKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stable application team key used to manage its identity and membership.
     */
    teamKey: string,
  }): CancelablePromise<IssueTeam> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/issue-teams/{team_key}',
      path: {
        'slug': slug,
        'team_key': teamKey,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Create or replace a team name and complete membership roster.
   * Membership grants no app access. Members must already be eligible app owners or active organization members. Mutations require deploy-write permission and session MFA. Teams referenced by issue assignments or routing rules cannot be deleted.
   * @returns IssueTeam Team identity and complete member roster.
   * @throws ApiError
   */
  public static putIssueTeam({
    slug,
    teamKey,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stable application team key used to manage its identity and membership.
     */
    teamKey: string,
    requestBody: PutIssueTeamRequest,
  }): CancelablePromise<IssueTeam> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/issue-teams/{team_key}',
      path: {
        'slug': slug,
        'team_key': teamKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `Team quota reached.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Delete an unused team.
   * Deletes the unused application team after checking that no issue assignments or routing rules reference it. Requires deploy-write permission and session MFA.
   * @returns void
   * @throws ApiError
   */
  public static deleteIssueTeam({
    slug,
    teamKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stable application team key used to manage its identity and membership.
     */
    teamKey: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/issue-teams/{team_key}',
      path: {
        'slug': slug,
        'team_key': teamKey,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `Team still owns issues or routing rules.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Compare observed release request health and issue signals over the last 24 hours.
   * Request counts expand telemetry row weights and span all traffic for each deployment. Issue signals use the selected environment. These are independent retained observations, not complete traffic, crash-free sessions, or a controlled experiment. Unknown request rates and deltas are null.
   * @returns IssueReleaseComparison Both deployment observations from one consistent database snapshot.
   * @throws ApiError
   */
  public static compareIssueReleases({
    slug,
    baseline,
    candidate,
    environment = 'application',
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Baseline deployment UUID for the issue health comparison.
     */
    baseline: string,
    /**
     * Candidate deployment UUID compared with the selected baseline.
     */
    candidate: string,
    /**
     * Issue environment included in both deployment health observations.
     */
    environment?: string,
  }): CancelablePromise<IssueReleaseComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/issue-release-comparison',
      path: {
        'slug': slug,
      },
      query: {
        'baseline': baseline,
        'candidate': candidate,
        'environment': environment,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Atomically assign, resolve, ignore, or reopen selected issue groups.
   * Requires deploy-write permission and session MFA. Up to 50 distinct issue UUIDs; merged aliases are acted on once and return one canonical issue. Any missing issue or invalid action rolls back the entire batch. Regrouping is excluded. Supports the standard Idempotency-Key header.
   * @returns BulkIssueActionResponse Canonical issue groups after the complete batch commits.
   * @throws ApiError
   */
  public static bulkActOnIssues({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: BulkIssueActionRequest,
  }): CancelablePromise<BulkIssueActionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/issues/bulk-actions',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `Idempotency conflict.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * List durable grouped application issues.
   * @returns ListIssuesResponse A bounded page of issues for this application.
   * @throws ApiError
   */
  public static listIssues({
    slug,
    state,
    environment,
    team,
    assignee,
    sort = 'recent',
    tag,
    minCustomers,
    cursor,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Filter by open, resolved, or ignored lifecycle state.
     */
    state?: string,
    /**
     * Exact issue environment namespace.
     */
    environment?: string,
    /**
     * Shared inbox for a team UUID in this app. Mutually exclusive with assignee.
     */
    team?: string,
    /**
     * Filter by me, unassigned, or an owner account UUID.
     */
    assignee?: string,
    /**
     * Issue ordering; impact ranks by verified distinct customers in the fixed 24-hour window.
     */
    sort?: 'recent' | 'impact',
    /**
     * Exact allowed operational key=value match on retained occurrences in the fixed 24-hour window.
     */
    tag?: string,
    /**
     * Return issues affecting at least this many verified distinct customers in the fixed 24-hour window.
     */
    minCustomers?: number,
    /**
     * Opaque next_cursor from the previous issue page.
     */
    cursor?: string,
  }): CancelablePromise<ListIssuesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/issues',
      path: {
        'slug': slug,
      },
      query: {
        'state': state,
        'environment': environment,
        'team': team,
        'assignee': assignee,
        'sort': sort,
        'tag': tag,
        'min_customers': minCustomers,
        'cursor': cursor,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `code: conflict`,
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
   * Read sanitized evidence, release history, activity, and observed customer impact.
   * @returns IssueDetail Issue evidence, verified impact, and paginated history.
   * @throws ApiError
   */
  public static getIssue({
    slug,
    issueId,
    since,
    eventCursor,
    releaseCursor,
    activityCursor,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the durable issue within this app.
     */
    issueId: string,
    /**
     * RFC3339 impact-window start, clamped to plan retention.
     */
    since?: string,
    /**
     * Opaque next_event_cursor for earlier occurrences.
     */
    eventCursor?: string,
    /**
     * Opaque next_release_cursor for earlier deployment history.
     */
    releaseCursor?: string,
    /**
     * Opaque next_activity_cursor for earlier actions.
     */
    activityCursor?: string,
  }): CancelablePromise<IssueDetail> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/issues/{issue_id}',
      path: {
        'slug': slug,
        'issue_id': issueId,
      },
      query: {
        'since': since,
        'event_cursor': eventCursor,
        'release_cursor': releaseCursor,
        'activity_cursor': activityCursor,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `code: conflict`,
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
   * Permanently delete a standalone issue and its retained history.
   * Split linked groups and remove derived branches first. A later occurrence may create a new issue.
   * @returns void
   * @throws ApiError
   */
  public static deleteIssue({
    slug,
    issueId,
    abandonUnconfirmedTickets = false,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the durable issue within this app.
     */
    issueId: string,
    /**
     * Explicitly abandon expired unconfirmed ticket dispatches. The provider may still have created a ticket, and deleting the issue removes its recovery receipt. Confirmed unattached tickets still block deletion.
     */
    abandonUnconfirmedTickets?: boolean,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/issues/{issue_id}',
      path: {
        'slug': slug,
        'issue_id': issueId,
      },
      query: {
        'abandon_unconfirmed_tickets': abandonUnconfirmedTickets,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `code: conflict`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Preview exact occurrence matches without changing grouping.
   * Read-only snapshot of all retained evidence for one original identity. Missing lifetime evidence remains unclassified. Every populated matcher must equal the sanitized stored value.
   * @returns IssueSplitPreview Retained match counts, unavailable history, and bounded matching IDs.
   * @throws ApiError
   */
  public static previewIssueSplit({
    slug,
    issueId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Original fingerprint identity within this app, including a linked member.
     */
    issueId: string,
    requestBody: IssueSplitMatcher,
  }): CancelablePromise<IssueSplitPreview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/issues/{issue_id}/split-preview',
      path: {
        'slug': slug,
        'issue_id': issueId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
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
   * Split retained matches and route future matching captures.
   * Creates an immutable ordered rule and an open branch with the source canonical owner. Repeating the same source and matcher returns the existing rule without replaying evidence. At most eight rules, including disabled rules, per source. Branches count toward issue storage limits.
   * @returns IssueSplitRule Rule and branch created with actor-attributed activity.
   * @throws ApiError
   */
  public static createIssueSplitRule({
    slug,
    issueId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the original fingerprint source; derived branches cannot have nested rules.
     */
    issueId: string,
    requestBody: IssueSplitMatcher,
  }): CancelablePromise<IssueSplitRule> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/issues/{issue_id}/split-rules',
      path: {
        'slug': slug,
        'issue_id': issueId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `code: conflict`,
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
   * Enable or disable an existing occurrence routing rule.
   * Changes future routing only. Existing evidence, prior retry destinations, matcher, and priority remain unchanged.
   * @returns IssueSplitRule Rule state returned; changes append actor-attributed activity.
   * @throws ApiError
   */
  public static updateIssueSplitRule({
    slug,
    issueId,
    ruleId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the original source owning the routing rule whose enabled state should change.
     */
    issueId: string,
    /**
     * Immutable rule UUID belonging to the source issue.
     */
    ruleId: string,
    requestBody: IssueSplitRuleUpdate,
  }): CancelablePromise<IssueSplitRule> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/apps/{slug}/issues/{issue_id}/split-rules/{rule_id}',
      path: {
        'slug': slug,
        'issue_id': issueId,
        'rule_id': ruleId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `code: conflict`,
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
   * Disable a split rule and merge its isolated branch atomically.
   * Requires the reviewed canonical source ID. Rejects changed destinations and unrelated branch links. Destination owner and lifecycle win. Existing occurrence provenance and original counters remain intact. Other enabled rules continue routing by priority. A repeated completed undo is a no-op.
   * @returns IssueSplitRule Disabled rule; its branch is combined with the reviewed source group.
   * @throws ApiError
   */
  public static undoIssueSplitRule({
    slug,
    issueId,
    ruleId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Original source issue UUID owning the rule to undo.
     */
    issueId: string,
    /**
     * Rule UUID to disable and combine with its reviewed source group.
     */
    ruleId: string,
    requestBody: IssueSplitRuleUndoRequest,
  }): CancelablePromise<IssueSplitRule> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/issues/{issue_id}/split-rules/{rule_id}/undo',
      path: {
        'slug': slug,
        'issue_id': issueId,
        'rule_id': ruleId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `code: conflict`,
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
   * Assign, resolve in a deployment, reopen, or ignore an issue.
   * @returns Issue Issue state or ownership updated with audited activity.
   * @throws ApiError
   */
  public static actOnIssue({
    slug,
    issueId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the issue whose ownership or lifecycle should change.
     */
    issueId: string,
    requestBody: IssueActionRequest,
  }): CancelablePromise<Issue> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/issues/{issue_id}/actions',
      path: {
        'slug': slug,
        'issue_id': issueId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `code: conflict`,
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
   * Create a reporting-only credential bound to one app and deployment.
   * @returns IssueIngestToken Reporting credential created; the secret is shown once.
   * @throws ApiError
   */
  public static createIssueIngestToken({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateIssueIngestTokenRequest,
  }): CancelablePromise<IssueIngestToken> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/issue-ingest-tokens',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `code: conflict`,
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
   * List issue ingest credential metadata.
   * @returns ListIssueIngestTokensResponse Reporting credential metadata without bearer secrets.
   * @throws ApiError
   */
  public static listIssueIngestTokens({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ListIssueIngestTokensResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/issue-ingest-tokens',
      path: {
        'slug': slug,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `code: conflict`,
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
   * Revoke an issue ingest credential.
   * @returns void
   * @throws ApiError
   */
  public static revokeIssueIngestToken({
    slug,
    tokenId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the reporting credential to revoke.
     */
    tokenId: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/issue-ingest-tokens/{token_id}',
      path: {
        'slug': slug,
        'token_id': tokenId,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `code: conflict`,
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
   * Per-app customer-facing automatic error grouping summary.
   * Sentry-style grouped error view scoped to a customer's
   * app. One row per `(account_id, app_id, fingerprint)` over
   * the requested `[since, until]` window, sorted by `count
   * DESC, last_seen_at DESC, fingerprint ASC`. Distinct from
   * `GET /v1/apps/{slug}/slo` which is
   * the closed-set SLO summary (`1h` / `24h` / `7d`) — the
   * errors summary uses a continuous `[since, until]` window
   * with an explicit RFC3339Nano stamp instead.
   *
   * The window is clamped to `AppErrorsWindowMaxHours` (168h).
   * When the clamp fires, `window_clamped` is true so the
   * dashboard can render a "you widened the window past the
   * cap" tile. The endpoint returns 200 with `items: []`
   * when no fingerprints are present in the window — never
   * 404. Cross-account slug is a 404 (IDOR-safe; the error
   * is byte-identical to a real "no such app" 404).
   *
   * Fingerprints are derived at write time as
   * `sha256(route_template || "\x1f" || http_status ||
   * "\x1f" || error_class)`. The route is the matched
   * template (e.g. `/users/{id}`), NEVER the expanded URL —
   * this is the load-bearing cardinality fix that keeps the
   * top-N bounded.
   *
   * @returns AppErrorsSummaryResponse The grouped error summary.
   * @throws ApiError
   */
  public static getAppErrorsSummary({
    slug,
    since,
    until,
    cursor,
    limit = 20,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * RFC3339Nano UTC window start. Defaults to `until - 24h`.
     */
    since?: string | null,
    /**
     * RFC3339Nano UTC window end. Defaults to `now()`.
     */
    until?: string | null,
    /**
     * Opaque pagination cursor from the previous response's `next_cursor`. Empty for the first page.
     */
    cursor?: string | null,
    /**
     * Page size. Default `AppErrorsSummaryDefaultLimit=20`, capped at `AppErrorsSummaryMaxLimit=100`.
     */
    limit?: number,
  }): CancelablePromise<AppErrorsSummaryResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/errors/summary',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
        'until': until,
        'cursor': cursor,
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `Plan does not unlock the per-app error surfacing. Free
        plan — Hobby or above required. The gate runs BEFORE
        \`loadApp\` so a Free customer probing a slug never gets
        a 404 (slug-leak guard).
        `,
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
   * Per-fingerprint drill-down rows.
   * Cursor-paginated drill-down over the request rows that
   * landed on this fingerprint. Returns 404 when the
   * fingerprint has been purged by the retention cron or
   * never existed; the cross-account slug case is also 404
   * (IDOR-safe byte-identical to a real "no such app" 404).
   *
   * @returns AppErrorRequestsResponse The drill-down rows (newest-first).
   * @throws ApiError
   */
  public static listAppErrorRequests({
    slug,
    fingerprint,
    cursor,
    limit = 20,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * 64-hex-char SHA-256 fingerprint of the error group; sha256(route_template || 0x1f || status || 0x1f || error_class).
     */
    fingerprint: string,
    /**
     * Opaque pagination cursor (received_at, request_id compound). Empty for the first page.
     */
    cursor?: string | null,
    /**
     * Page size. Default `AppErrorsSummaryDefaultLimit=20`.
     */
    limit?: number,
  }): CancelablePromise<AppErrorRequestsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/errors/{fingerprint}',
      path: {
        'slug': slug,
        'fingerprint': fingerprint,
      },
      query: {
        'cursor': cursor,
        'limit': limit,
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
   * Single oldest sample row + redacted headers.
   * Returns the OLDEST request row for the fingerprint plus
   * the redacted `headers_sample` (jsonb-decoded) and the
   * list of `redactions_applied` pattern names so the
   * dashboard can render a "we redacted X / Y / Z" badge.
   * Returns 404 when the fingerprint has been purged.
   *
   * @returns AppErrorSampleResponse The sample row.
   * @throws ApiError
   */
  public static getAppErrorSample({
    slug,
    fingerprint,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * 64-hex-char SHA-256 fingerprint to inspect; the oldest request row for this group is returned with its redacted headers.
     */
    fingerprint: string,
  }): CancelablePromise<AppErrorSampleResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/errors/{fingerprint}/first',
      path: {
        'slug': slug,
        'fingerprint': fingerprint,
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
   * Per-app request telemetry.
   * Recent request telemetry rows for an app — status, latency_ms, route,
   * method, deployment_id, cold_boot, trace_id, received_at, and the
   * number of original requests represented by each collapsed row. Rows
   * are split by bounded latency bucket so aggregate percentiles retain
   * distribution signal; `latency_ms` is that bucket's inclusive upper
   * bound (and can therefore be slightly conservative).
   * The endpoint is plan-gated by
   * `DebugTelemetryEnabled` (Free off; Hobby/Pro/Scale on).
   * The window is clamped to `DebugTelemetryRetentionDays`
   * (Hobby 3d, Pro 7d, Scale 14d). When the clamp fires, the
   * effective `since` is returned in the response so the
   * dashboard can render a "you widened past the cap" tile. Results are
   * cursor-paginated in `(received_at DESC, id DESC)` order. The opaque
   * cursor pins the effective window, route, and every supplied filter, so callers can safely
   * walk pages while new telemetry arrives. `complete` is true only when
   * every retained row in that bounded window is present in the page.
   * Filters are applied before pagination and echoed in `filters` so an
   * incident link can be reproduced exactly.
   * Returns 200 with `requests: []` when no rows exist in the
   * window — never 404. Cross-account slug is 404 (IDOR-safe;
   * byte-identical to "no such app").
   *
   * @returns DebugTelemetryListResponse Page of recent request telemetry rows.
   * @throws ApiError
   */
  public static listAppDebugRequests({
    slug,
    from,
    until,
    method,
    minStatus,
    since,
    limit,
    exactRoute = false,
    warmOnly = false,
    route,
    deploymentId,
    status,
    coldBoot,
    consumerId,
    minLatencyMs,
    cursor,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Inclusive start of a fixed window. Supply with until and without since.
     */
    from?: string,
    /**
     * Exclusive end of a fixed window, at or before now.
     */
    until?: string,
    /**
     * Normalized HTTP method. With a method, route is matched as an exact telemetry label.
     */
    method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'HEAD' | 'OPTIONS' | 'OTHER',
    /**
     * Inclusive minimum HTTP response status.
     */
    minStatus?: number,
    /**
     * Duration or 'Nd' alias. Defaults to `24h`. Clamped to plan's `DebugTelemetryRetentionDays`.
     */
    since?: string | null,
    /**
     * Page size, default 20, max 200.
     */
    limit?: number | null,
    /**
     * Match only the supplied route label. Requires route.
     */
    exactRoute?: boolean,
    /**
     * Use the rollout comparison cohort. Excludes cold starts, platform refusals, pinned traffic, and long-lived streams.
     */
    warmOnly?: boolean,
    /**
     * Exact route-template filter.
     */
    route?: string | null,
    /**
     * Exact deployment UUID filter.
     */
    deploymentId?: string | null,
    /**
     * Exact HTTP status filter.
     */
    status?: number | null,
    /**
     * Filter cold-start requests when true, or warm requests when false.
     */
    coldBoot?: boolean | null,
    /**
     * Consumer UUID, or __anonymous__ for requests without a stable consumer identity.
     */
    consumerId?: string | null,
    /**
     * Minimum inclusive latency bucket bound in milliseconds.
     */
    minLatencyMs?: number | null,
    /**
     * Opaque next_cursor from a previous response. The cursor must be reused with the same app and filters.
     */
    cursor?: string | null,
  }): CancelablePromise<DebugTelemetryListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/debug/requests',
      path: {
        'slug': slug,
      },
      query: {
        'from': from,
        'until': until,
        'method': method,
        'min_status': minStatus,
        'since': since,
        'limit': limit,
        'exact_route': exactRoute,
        'warm_only': warmOnly,
        'route': route,
        'deployment_id': deploymentId,
        'status': status,
        'cold_boot': coldBoot,
        'consumer_id': consumerId,
        'min_latency_ms': minLatencyMs,
        'cursor': cursor,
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
   * Export retained request telemetry.
   * Downloads a bounded, metadata-only request-log artifact for the app.
   * The default format is newline-delimited JSON (`ndjson`); `csv` is
   * available for spreadsheet and support workflows. The export uses the
   * same plan retention boundary as the debugger list, never includes
   * request bodies, headers, source IPs, or raw span attributes, and is
   * capped at 10,000 rows. It takes the request list's filters.
   * `X-Faas-Request-Log-Window` and `X-Faas-Request-Log-Retention-Clamped`
   * describe the effective window applied to the artifact, and
   * `X-Faas-Request-Log-Truncated` says whether the row limit cut it short.
   * In CSV, a value that would start a spreadsheet formula is written
   * with a leading apostrophe.
   *
   * @returns binary Metadata-only request telemetry export.
   * @throws ApiError
   */
  public static exportAppDebugRequests({
    slug,
    from,
    until,
    method,
    minStatus,
    since,
    exactRoute = false,
    warmOnly = false,
    route,
    format = 'ndjson',
    limit,
    deploymentId,
    status,
    coldBoot,
    consumerId,
    minLatencyMs,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Include exported rows at or after this instant. Supply both export bounds instead of since.
     */
    from?: string,
    /**
     * Only export rows received before this instant, which must be at or before now.
     */
    until?: string,
    /**
     * Export this normalized HTTP method. A supplied route must match its full telemetry label.
     */
    method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'HEAD' | 'OPTIONS' | 'OTHER',
    /**
     * Only export rows whose HTTP status meets or exceeds this value.
     */
    minStatus?: number,
    /**
     * Lookback duration (for example `24h` or `3d`). Defaults to `24h` and is clamped to plan retention.
     */
    since?: string | null,
    /**
     * Export only exact matches for the route label supplied in route.
     */
    exactRoute?: boolean,
    /**
     * Export the rollout comparison cohort, excluding cold starts, platform refusals, pinned traffic, and long-lived streams.
     */
    warmOnly?: boolean,
    /**
     * Filter the exported rows by exact route template.
     */
    route?: string | null,
    /**
     * Export encoding.
     */
    format?: 'ndjson' | 'csv',
    /**
     * Maximum number of retained rows to export.
     */
    limit?: number | null,
    /**
     * Export only rows served by this deployment UUID.
     */
    deploymentId?: string | null,
    /**
     * Export only rows with this HTTP status.
     */
    status?: number | null,
    /**
     * Export only cold-start rows when true, or only warm rows when false.
     */
    coldBoot?: boolean | null,
    /**
     * Export only one consumer's rows (UUID), or __anonymous__ for rows without a stable consumer identity.
     */
    consumerId?: string | null,
    /**
     * Export only rows whose latency bucket bound is at least this many milliseconds.
     */
    minLatencyMs?: number | null,
  }): CancelablePromise<Blob> {
    return __request(this?.clientConfig ?? OpenAPI, {
      responseType: 'blob',
      method: 'GET',
      url: '/v1/apps/{slug}/debug/requests/export',
      path: {
        'slug': slug,
      },
      query: {
        'from': from,
        'until': until,
        'method': method,
        'min_status': minStatus,
        'since': since,
        'exact_route': exactRoute,
        'warm_only': warmOnly,
        'route': route,
        'format': format,
        'limit': limit,
        'deployment_id': deploymentId,
        'status': status,
        'cold_boot': coldBoot,
        'consumer_id': consumerId,
        'min_latency_ms': minLatencyMs,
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
   * Read observed request counts for an exact route.
   * By default, reads a five-minute window of passive request telemetry for
   * the selected app, environment, and currently serving deployments.
   * Extended windows require complete coverage and one release serving
   * at full traffic throughout the interval. Counts include the request
   * weight of retained rows and exclude platform refusals and
   * deployment-pinned traffic. Coverage reports whether the window can be
   * used. The optional example points to a retained 5xx. Failure samples
   * include up to five of the latest retained 5xx rows with weight one.
   * An optional comparison reads the full route windows before and after
   * the current release's recorded rollout within the past hour.
   * The latency signal can include an individual request at or above p95
   * from the same window, preferring HTTP 2xx.
   * It includes warm and cold-start request counts and the weighted p95
   * of each group when at least 100 requests were observed in that group.
   * With startup_group, it can also include an individual request closest
   * to that group's p95, regardless of the group's recovery verdict.
   *
   * @returns DebugRouteRecoveryEvidence Route recovery observation.
   * @throws ApiError
   */
  public static getAppDebugRouteRecovery({
    slug,
    method,
    path,
    until,
    windowMinutes,
    compareRollout = false,
    includeRuntime = false,
    compareSuccess = false,
    signal = 'errors',
    startupGroup,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Exact telemetry method.
     */
    method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'HEAD' | 'OPTIONS',
    /**
     * Exact normalized telemetry path without a query, fragment, or wildcard.
     */
    path: string,
    /**
     * Exclusive end at a closed minute boundary, at least 30 seconds in the past.
     */
    until: string,
    /**
     * Observation length in minutes. Omit for five minutes.
     */
    windowMinutes?: number,
    /**
     * Include observed rollout windows and any reason they cannot be compared.
     */
    compareRollout?: boolean,
    /**
     * Include terminal runtime events for sampled instances when at least three failures belong to one serving release. Cannot be combined with the latency signal.
     */
    includeRuntime?: boolean,
    /**
     * Include a retained 2xx sample from the release of the latest distinct 5xx. Prefers the same cold-boot flag, then the nearest recorded time.
     */
    compareSuccess?: boolean,
    /**
     * Select 5xx evidence or the exact route's count-weighted p95. Latency requires an unambiguous serving release and a window without telemetry gaps.
     */
    signal?: 'errors' | 'latency',
    /**
     * With signal=latency, select the startup group for the retained request nearest its p95.
     */
    startupGroup?: DebugRouteStartupGroup,
    /**
     * Registered environment slug. Omit for the default scope.
     */
    environment?: string,
  }): CancelablePromise<DebugRouteRecoveryEvidence> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/debug/requests/route-recovery',
      path: {
        'slug': slug,
      },
      query: {
        'method': method,
        'path': path,
        'until': until,
        'window_minutes': windowMinutes,
        'compare_rollout': compareRollout,
        'include_runtime': includeRuntime,
        'compare_success': compareSuccess,
        'signal': signal,
        'startup_group': startupGroup,
        'environment': environment,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Find serving routes with recurring 5xx or a latency regression.
   * Reads one closed five-minute window for the selected app, environment
   * and currently serving deployments. Counts use retained request weights
   * and exclude platform refusals and deployment-pinned traffic. Up to ten
   * findings are returned with confirmed failures first, ordered by 5xx
   * count. Sparse or unattributed traffic can make a finding inconclusive.
   * With signal=latency, returns the largest verified count-weighted p95
   * increase across comparable windows and a retained slow request when available.
   * A faster sample, when available, is an individual 2xx below the current
   * p95 with the same route, release, window, and cold-start status.
   * The matched windows include request counts and p95 by cold-start status
   * when enough requests were observed in a group.
   * A cold-start sample can identify one individual request with a recorded
   * wake from the same route, release, and current window.
   * Supply method and path with signal=latency to compare one route across
   * those windows, including when its p95 stayed within the baseline range.
   * Supply startup_group with signal=latency to select a slow sample at or
   * above the group's current p95 and a faster 2xx below it. With method
   * and path, the group applies to that route. Without them, routes rank by
   * the largest p95 increase in the group, with at least 100 group requests
   * in each window. Both overall and startup-group measurements are returned.
   * A verified startup-group regression can also include a retained
   * baseline request closest to that group's baseline p95.
   *
   * @returns DebugRouteDiscovery Scoped route findings and evidence coverage.
   * @throws ApiError
   */
  public static getAppDebugRouteDiscovery({
    slug,
    until,
    environment,
    signal = 'errors',
    startupGroup,
    method,
    path,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * End of the discovery window at a minute boundary at least 30 seconds ago.
     */
    until: string,
    /**
     * Environment whose serving routes are ranked. Omit to rank the default scope.
     */
    environment?: string,
    /**
     * Select recurring 5xx or compare p95 latency.
     */
    signal?: 'errors' | 'latency',
    /**
     * Use this startup group with signal=latency for request samples and route ranking. Supply method and path to compare an exact route.
     */
    startupGroup?: DebugRouteStartupGroup,
    /**
     * Exact telemetry method. Supply with path and signal=latency.
     */
    method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'HEAD' | 'OPTIONS',
    /**
     * Exact normalized telemetry path without a query, fragment, or wildcard. Supply with method and signal=latency.
     */
    path?: string,
  }): CancelablePromise<DebugRouteDiscovery> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/debug/requests/route-discovery',
      path: {
        'slug': slug,
      },
      query: {
        'until': until,
        'environment': environment,
        'signal': signal,
        'startup_group': startupGroup,
        'method': method,
        'path': path,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read observed debugger signal coverage.
   * Returns bounded, weighted coverage for the debugger signals
   * attached to retained request telemetry in the requested window.
   * Counts are split between stored aggregate rows and the original
   * requests those rows represent. Rates are relative to represented
   * requests only; the platform does not infer a capture denominator for
   * requests dropped before persistence. Plan-gated by
   * `DebugTelemetryEnabled` and clamped to `DebugTelemetryRetentionDays`.
   *
   * @returns DebugCoverageResponse Observed debugger signal coverage.
   * @throws ApiError
   */
  public static getAppDebugCoverage({
    slug,
    since,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Lookback duration (e.g. 30m, 24h, 3d). Defaults to 24h and is clamped by plan retention.
     */
    since?: string | null,
  }): CancelablePromise<DebugCoverageResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/debug/coverage',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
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
   * Historical dependency latency and regressions.
   * Returns bounded dependency percentiles and error rates derived from
   * retained, redacted span summaries. The result compares the newer and
   * older halves of the selected window to flag a dependency regression,
   * and includes normalized parent-to-child impact edges with exclusive
   * wall-time percentiles. Each edge includes up to three representative
   * request identifiers for the current slowest sample, baseline slowest
   * sample, and an error sample when available; use them with the request
   * evidence endpoint for drill-down.
   * Raw span attributes, destinations, request bodies, and credentials
   * are never returned. Span evidence is sampled and the response marks
   * row/cardinality truncation explicitly. Plan-gated by
   * `DebugTelemetryEnabled` and clamped to `DebugTelemetryRetentionDays`.
   *
   * @returns DebugDependencyLatencyResponse Historical dependency latency aggregates.
   * @throws ApiError
   */
  public static getAppDebugDependencyLatency({
    slug,
    since,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Optional dependency-history lookback; defaults to the recent 24-hour window and is bounded by plan retention.
     */
    since?: string | null,
  }): CancelablePromise<DebugDependencyLatencyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/debug/dependencies',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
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
   * Historical critical-path regressions.
   * Returns bounded canonical critical paths reconstructed from retained,
   * redacted span summaries. The result compares the newer and older
   * halves of the selected window to flag a path regression. Raw span
   * attributes, destinations, request bodies, and credentials are never
   * returned. Each path includes up to three representative request
   * identifiers (current slowest, baseline slowest, and an error sample
   * when available) plus the largest uncovered segment attribution. Span
   * evidence is sampled and the response marks row, path-cardinality, and
   * incomplete-parent coverage explicitly.
   * Plan-gated by `DebugTelemetryEnabled` and clamped to
   * `DebugTelemetryRetentionDays`.
   *
   * @returns DebugCriticalPathHistoryResponse Historical critical-path aggregates.
   * @throws ApiError
   */
  public static getAppDebugCriticalPaths({
    slug,
    since,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Optional critical-path lookback; defaults to the recent 24-hour window and is bounded by plan retention.
     */
    since?: string | null,
  }): CancelablePromise<DebugCriticalPathHistoryResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/debug/critical-paths',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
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
   * Explain why an app is still running.
   * Returns observed scheduler causes that prevented an application from
   * parking during the requested window. Causes are evidence-shaped: the
   * response reports request activity, open connections, tail tasks,
   * configured or temporary warm floors, cooldowns, and workload modes
   * when those signals were observed. It does not estimate a saving or
   * infer a protocol that was not instrumented. Plan-gated by
   * `DebugTelemetryEnabled` and clamped to `DebugTelemetryRetentionDays`.
   *
   * @returns DebugRunningResponse Observed causes explaining why the app remained resident.
   * @throws ApiError
   */
  public static getAppDebugRunning({
    slug,
    since,
    limit,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Optional lookback window for scheduler observations (e.g. 30m, 24h, 3d); defaults to 24h and is clamped by plan retention.
     */
    since?: string | null,
    /**
     * Maximum number of recent observations to return; default 20, max 100.
     */
    limit?: number | null,
  }): CancelablePromise<DebugRunningResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/debug/running',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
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
   * Summarize an app's health, release, regressions, and recent failures.
   * One answer to "is this app healthy, and if not where do I look?": the
   * serving deployments' requests, server errors, and p95 over the window,
   * the canary rollout in flight or rolled back inside the window (with
   * its request evidence), open debugger regressions, the newest
   * server-error requests, and a verdict (`failing`, `rolled_back`,
   * `degraded`, `releasing`, `healthy`, or `idle`) with a one-line
   * headline. Plan-gated by `DebugTelemetryEnabled`; the window is clamped
   * to `DebugTelemetryRetentionDays`.
   *
   * @returns DebugStatusResponse The app's debug status.
   * @throws ApiError
   */
  public static getAppDebugStatus({
    slug,
    since,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Optional lookback window (e.g. 30m, 1h, 24h); defaults to 1h and is clamped by plan retention.
     */
    since?: string | null,
  }): CancelablePromise<DebugStatusResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/debug/status',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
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
   * Explain why a release was rolled back or is held.
   * Explains the app's newest canary rollout, or `deployment_id`, with
   * request evidence: the safe-release decision that rolled it back, holds
   * it, or advanced it; the candidate's routes compared with the stable
   * deployment over the decision window, worst first; example requests
   * that show the problem; and the candidate's open regressions. The
   * evidence is read from request telemetry at request time and is not
   * stored with the decision. `state` is `none` when no recent deployment
   * had a canary rollout. Plan-gated by `DebugTelemetryEnabled`; the
   * window is clamped to `DebugTelemetryRetentionDays`.
   *
   * @returns DebugRolloutExplanation The rollout explanation.
   * @throws ApiError
   */
  public static getAppDebugRollout({
    slug,
    deploymentId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Deployment to explain; defaults to the newest of the app's recent deployments with a canary rollout.
     */
    deploymentId?: string | null,
  }): CancelablePromise<DebugRolloutExplanation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/debug/rollout',
      path: {
        'slug': slug,
      },
      query: {
        'deployment_id': deploymentId,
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
   * Get one request telemetry record.
   * Resolves an exact public x-faas-request-id through the durable,
   * app-scoped request-ID journal, then enriches it from detailed request
   * telemetry when that sampled row exists. If only the identity mapping
   * remains, the response sets `evidence_status` to `request_id_only` and
   * includes the W3C `trace_id` separately when available. Internal
   * telemetry row UUIDs remain accepted for compatibility. The lookup is
   * scoped to the app resolved from `slug`, so an ID belonging to another
   * app is returned as not found. This direct lookup is not limited to the
   * first page of recent requests. Plan-gated by `DebugTelemetryEnabled`.
   *
   * @returns DebugTelemetryRequestItem Request telemetry record.
   * @throws ApiError
   */
  public static getAppDebugRequest({
    slug,
    reqId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Public x-faas-request-id from the response, or the internal telemetry row UUID for compatibility.
     */
    reqId: string,
  }): CancelablePromise<DebugTelemetryRequestItem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/debug/requests/{req_id}',
      path: {
        'slug': slug,
        'req_id': reqId,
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
   * Get request evidence and explanation.
   * Returns a deterministic request/wake timeline plus bounded,
   * redacted span evidence for one request and links it to a matching
   * active regression observation when one exists. Database statements are sanitized fingerprints; raw
   * attributes, status messages, request bodies, and headers are
   * never returned. The explanation is deterministic and suitable
   * as input to a future asynchronous synthesis layer. Plan-gated
   * by DebugTelemetryEnabled.
   *
   * @returns DebugRequestEvidenceResponse Request evidence and deterministic explanation.
   * @throws ApiError
   */
  public static getAppDebugRequestEvidence({
    slug,
    reqId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Public x-faas-request-id whose evidence should be retrieved; internal telemetry row UUIDs remain accepted for compatibility.
     */
    reqId: string,
  }): CancelablePromise<DebugRequestEvidenceResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/debug/requests/{req_id}/evidence',
      path: {
        'slug': slug,
        'req_id': reqId,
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
        503: `code: debug_regressions_unavailable — the debugger regression table or read query is unavailable; check database migrations and readiness, then retry.`,
      },
    });
  }
  /**
   * Draft an API sandbox scenario from a retained request.
   * Read-only endpoint for the serving release, method, and any matching declared route. Supply synthetic inputs and the desired expected status before saving.
   * @returns APISandboxScenarioDraft Starting metadata for a private scenario draft.
   * @throws ApiError
   */
  public static getDebugApiSandboxScenarioDraft({
    slug,
    reqId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Public request ID or internal telemetry row UUID.
     */
    reqId: string,
  }): CancelablePromise<APISandboxScenarioDraft> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/debug/requests/{req_id}/sandbox-scenario-draft',
      path: {
        'slug': slug,
        'req_id': reqId,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `The caller may not access the source app.`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Request evidence or scenario storage is unavailable.`,
      },
    });
  }
  /**
   * Active regression observations.
   * Returns regression observations written by the
   * debug_regression_observations table — surfaces per-route
   * p95 regressions detected by the regression cron. Ordered by
   * regression_factor DESC, last_detected_at DESC (worst
   * first). Plan-gated by DebugTelemetryEnabled. The window
   * is clamped to DebugTelemetryRetentionDays.
   *
   * @returns DebugRegressionsResponse Page of active regression observations.
   * @throws ApiError
   */
  public static listAppDebugRegressions({
    slug,
    since,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Duration or 'Nd' alias. Defaults to `1h`.
     */
    since?: string | null,
  }): CancelablePromise<DebugRegressionsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/debug/regressions',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
      },
      errors: {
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
        503: `code: debug_regressions_unavailable — the debugger regression table or read query is unavailable; check database migrations and readiness, then retry.`,
      },
    });
  }
  /**
   * Update regression triage state.
   * Acknowledge, temporarily dismiss, resolve, or reopen one
   * deployment/route regression observation. This changes debugger
   * workflow metadata only; it never changes deployment traffic.
   * `dismissed_until` is required only for dismiss and defaults to 24h
   * when omitted. The server caps dismissals at 30 days.
   * Use the dedicated checked actions endpoint for mandatory app/version
   * guards. Legacy PATCH clients retain unguarded workflow transitions.
   *
   * @returns DebugRegressionActionResponse Updated regression observation.
   * @throws ApiError
   */
  public static updateAppDebugRegression({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: DebugRegressionActionRequest,
  }): CancelablePromise<DebugRegressionActionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/apps/{slug}/debug/regressions',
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
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: debug_regressions_unavailable — the debugger regression table or read query is unavailable; check database migrations and readiness, then retry.`,
      },
    });
  }
  /**
   * Apply a checked regression triage action.
   * Atomically requires the exact app identity and observation version from
   * the review endpoint. A changed or missing observation returns 409
   * regression_changed. Requires app write permissions, MFA and debugger
   * entitlement. Records the review reason in native audit metadata. Retry
   * with the exact same body after an ambiguous response to recover the
   * original receipt. The observation update, reason and receipt commit in
   * one database transaction. Operation identity binds the complete checked
   * body and account, independently of the caller's Idempotency-Key header.
   * Native replay uses the existing 24-hour cache retention. This dedicated route fails closed on
   * older API nodes; it never falls back to the legacy unguarded PATCH.
   * Changes triage metadata only, without changing traffic or proving health.
   *
   * @returns DebugRegressionActionResponse Checked triage receipt and updated observation.
   * @throws ApiError
   */
  public static applyAppDebugRegressionAction({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: GuardedDebugRegressionActionRequest,
  }): CancelablePromise<DebugRegressionActionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/debug/regressions/actions',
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
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: debug_regressions_unavailable — the debugger regression table or read query is unavailable; check database migrations and readiness, then retry.`,
      },
    });
  }
  /**
   * Review one exact regression workflow observation.
   * Includes acknowledged, dismissed and resolved observations without inbox
   * visibility filters. The opaque version changes on every database update,
   * including detector refreshes and legacy triage actions. Supply app_id as
   * expected_app_id and version as expected_version on the dedicated checked actions endpoint.
   * Requires ordinary app read permissions, MFA and debugger entitlement.
   * Read-only; no collection, traffic changes or health assessment.
   *
   * @returns DebugRegressionReview Exact versioned workflow observation.
   * @throws ApiError
   */
  public static getAppDebugRegressionReview({
    slug,
    deploymentId,
    route,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Exact retained observation deployment identity.
     */
    deploymentId: string,
    /**
     * Exact stored route label, including method when present.
     */
    route: string,
  }): CancelablePromise<DebugRegressionReview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/debug/regressions/review',
      path: {
        'slug': slug,
      },
      query: {
        'deployment_id': deploymentId,
        'route': route,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: debug_regressions_unavailable — the debugger regression table or read query is unavailable; check database migrations and readiness, then retry.`,
      },
    });
  }
  /**
   * Per-route latency compare.
   * Compares two deployments' per-route latency distributions and returns
   * p50/p95/p99, represented request counts, 5xx counts, and slow counts for the same samples.
   * Request trace_breakdown with one exact route label to inspect a bounded
   * sample for database and outbound HTTP patterns on retained critical paths.
   * The default is a shared one-hour window.
   * Set an empty before_after object to compare the 30 minutes on each side
   * of a verified full traffic handoff. Set both before_after end timestamps
   * to select two manual windows of equal requested length. since overrides
   * the duration in either mode. until applies only to a shared window.
   * Use rollout_stage to list recorded traffic stages for the pair or to
   * compare both releases over the same complete minutes of one stage.
   * Rollout stage selection replaces since, until, and before_after.
   * Set windows to replay the exact effective intervals of a saved comparison.
   * A saved rollout also requires its recorded stage ID. The server validates
   * the original handoff or stage and returns a conflict if a saved interval
   * has fallen outside retention.
   * Returns the effective UTC bounds, with retention and settling flags
   * for each before/after window.
   * Invalid lookbacks, invalid/future until values, and windows wholly
   * outside current plan retention are rejected. Reads retained telemetry
   * without replaying requests or writing platform state. Plan-gated by
   * DebugTelemetryEnabled.
   *
   * @returns DebugCompareResponse Per-route compare stats.
   * @throws ApiError
   */
  public static compareAppDebugDeployments({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: DebugCompareRequest,
  }): CancelablePromise<DebugCompareResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/debug/compare',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
        409: `The recorded handoff is unavailable, target telemetry is still settling, or the saved window has expired.`,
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
   * List saved comparisons for a release.
   * The default view lists saved snapshots newest first. Select rollout_stages for recorded stages in start order, including capture status and links to saved snapshots.
   * @returns ReleasePerformanceSnapshotList Snapshot summaries or recorded canary stages and promotions, according to the selected view.
   * @throws ApiError
   */
  public static listAppReleasePerformanceSnapshots({
    slug,
    deploymentId,
    before,
    view,
    after,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Deployment UUID whose saved comparisons or rollout stages are requested.
     */
    deploymentId: string,
    /**
     * next_before from the previous page of this release’s snapshots.
     */
    before?: string,
    /**
     * Select recorded canary stages and promotions in start order. Omit to list saved snapshots.
     */
    view?: 'rollout_stages',
    /**
     * The previous page's next_after in the rollout_stages view.
     */
    after?: string,
  }): CancelablePromise<ReleasePerformanceSnapshotList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/release-performance-snapshots',
      path: {
        'slug': slug,
      },
      query: {
        'deployment_id': deploymentId,
        'before': before,
        'view': view,
        'after': after,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Save an observed release comparison to history.
   * Supply the comparison response and any trace comparison responses with their snapshot proofs intact. Identical evidence returns the existing snapshot.
   * @returns ReleasePerformanceSnapshot An identical snapshot already exists.
   * @throws ApiError
   */
  public static saveAppReleasePerformanceSnapshot({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SaveReleasePerformanceSnapshotRequest,
  }): CancelablePromise<ReleasePerformanceSnapshot> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/release-performance-snapshots',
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
      },
    });
  }
  /**
   * Read an immutable release performance snapshot.
   * The recorded results remain available after live request telemetry expires. Evidence expiry fields use the current plan’s request retention.
   * @returns ReleasePerformanceSnapshot Recorded comparison and opening trace breakdowns.
   * @throws ApiError
   */
  public static getAppReleasePerformanceSnapshot({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the saved performance comparison.
     */
    id: string,
  }): CancelablePromise<ReleasePerformanceSnapshot> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/release-performance-snapshots/{id}',
      path: {
        'slug': slug,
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
   * Replay a retained request through its mirror rule.
   * Reissues the retained request metadata through the enabled mirror
   * rule for the deployment that served it. Raw request bodies and
   * credentials are not retained, so the mirror receives an empty body
   * and platform-owned replay metadata only. The returned invocation ID
   * can be polled for the comparison result. Plan-gated by
   * DebugTelemetryEnabled; requires ScopesDeployWriteSurface.
   *
   * @returns DebugReplayResponse Replay invocation queued for mirror execution.
   * @throws ApiError
   */
  public static replayAppDebugRequest({
    slug,
    reqId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Public x-faas-request-id to replay; internal telemetry row UUIDs remain accepted for compatibility.
     */
    reqId: string,
    requestBody?: DebugReplayRequest,
  }): CancelablePromise<DebugReplayResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/debug/requests/{req_id}/replay',
      path: {
        'slug': slug,
        'req_id': reqId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
        409: `No enabled mirror rule targets the deployment that served the
        retained request. Returns \`debug_replay_unsupported\`.
        `,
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
   * Resolve connected GitHub source and optionally check declared production configuration without building.
   * @returns SourceReviewResponse Immutable source and configuration review, excluding credentials.
   * @throws ApiError
   */
  public static reviewSourceRef({
    slug,
    requestBody,
  }: {
    /**
     * Application slug for Git source resolution.
     */
    slug: string,
    requestBody: SourceReviewRequest,
  }): CancelablePromise<SourceReviewResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/source-review',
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
   * Read an app's service wake-ahead opt-in.
   * Service wake-ahead is off by default. When it is on and this
   * app starts a cold wake, the gateway also starts restoring the services
   * it has measured this app calling soon after it wakes, so their restores
   * overlap instead of running one after another. Measurement is per
   * gateway and needs at least 20 observed wakes of this app before any
   * service is woken ahead. Woken services are billed like any other
   * running instance. Requires app read access and completed MFA.
   *
   * @returns ServiceWakeAheadResponse The app's wake-ahead opt-in.
   * @throws ApiError
   */
  public static getServiceWakeAhead({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ServiceWakeAheadResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/service-wake-ahead',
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Turn an app's service wake-ahead on or off.
   * Sets the opt-in. Gateways apply the change within 30 seconds.
   * Wake-ahead never starts while fleet residency is at or above 60% of the
   * admission ceiling, never parks other instances to make room, and goes
   * through the same admission and plan concurrency limits as a request.
   * Requires deploy write access and completed MFA. Body limit is 1 KiB.
   *
   * @returns ServiceWakeAheadResponse The updated opt-in.
   * @throws ApiError
   */
  public static setServiceWakeAhead({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SetServiceWakeAheadRequest,
  }): CancelablePromise<ServiceWakeAheadResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/service-wake-ahead',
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
   * Manually park all running instances.
   * @returns void
   * @throws ApiError
   */
  public static parkApp({
    slug,
    fresh = false,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * For isolated previews, invalidate snapshots after drain so the next request cold-boots from the artifact. Production apps reject fresh parking.
     */
    fresh?: boolean,
    requestBody?: {
      /**
       * The deployment UUID to compare atomically before parking. A stale or absent current deployment returns 409 without parking; reuse this UUID on drain retries.
       */
      expected_deployment_id?: string;
    },
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/park',
      path: {
        'slug': slug,
      },
      query: {
        'fresh': fresh,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Park instances only if the latest deployment matches.
   * Unsupported control planes reject this route without parking. Clients must never fall back to unconditional parking.
   * @returns void
   * @throws ApiError
   */
  public static parkAppIfDeployment({
    slug,
    requestBody,
    fresh = false,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: {
      /**
       * Compare the latest app deployment atomically with parking. A changed or missing deployment returns 409 without parking; resend the same guard on drain retries.
       */
      expected_deployment_id: string;
    },
    /**
     * For an isolated preview, invalidate its snapshots after all instances drain so the next request cold-boots from the artifact. Production apps reject this option.
     */
    fresh?: boolean,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/park/conditional',
      path: {
        'slug': slug,
      },
      query: {
        'fresh': fresh,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Queue a durable instance pre-warm.
   * @returns AppWakeResponse The app already has a routable running instance; no wake is queued. wake_id is that instance's wake id.
   * @throws ApiError
   */
  public static wakeApp({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<AppWakeResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/wake',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: admission_refused — the account's spend cap (accounts.overage_cap_cents) is met/exceeded by the current-month overage. Schedd refuses new wakes until the customer raises or clears the cap via POST /v1/account/overage-cap. The Limit / Observed fields carry the cap and current overage in integer cents so a script can compute "how much to raise" without parsing prose. No Retry-After: the cap is a deliberate customer budget, not back-pressure.`,
        404: `code: not_found`,
        429: `code: plan_limit_concurrency`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Restart an app.
   * Parks every live instance, captures a fresh snapshot, and queues one
   * replacement wake. Requests are single-flight per app; the returned
   * wake_id identifies the replacement wake in the wake timeline. With
   * `fresh=true`, destroys live instances without capturing process memory,
   * invalidates cached snapshots, and cold-boots with the latest environment
   * and secrets. The fresh path is durably queued.
   * For `fresh=true`, use the returned `wake_id` with
   * `GET /v1/apps/{slug}/runtime-config-restarts/{wake_id}` to inspect
   * queued, running, retrying, completed, or failed status and any safe
   * failure reason.
   * With `fresh=true&scope=<env>`, only the deployment serving that
   * environment restarts, so a staging secret change leaves production
   * running. `production` resolves to the scope serving it; the default
   * lane, and any scope that is not a project environment, restart every
   * live deployment. When nothing of the environment is running the
   * response is `200` with `not_running` (AppRestartNotRunningResponse):
   * its next wake boots with the current configuration.
   *
   * @returns AppRestartNotRunningResponse Nothing of the named environment is running, so nothing restarted.
   * @returns AppRestartResponse Restart accepted.
   * @throws ApiError
   */
  public static restartApp({
    slug,
    idempotencyKey,
    fresh = false,
    scope,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
    /**
     * Cold-boot with current runtime configuration instead of capturing/restoring process memory.
     */
    fresh?: boolean,
    /**
     * Env scope whose deployment a fresh restart replaces. Requires `fresh=true`.
     */
    scope?: string,
  }): CancelablePromise<AppRestartNotRunningResponse | AppRestartResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/restart',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      query: {
        'fresh': fresh,
        'scope': scope,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        402: `code: admission_refused — the account's spend cap (accounts.overage_cap_cents) is met/exceeded by the current-month overage. Schedd refuses new wakes until the customer raises or clears the cap via POST /v1/account/overage-cap. The Limit / Observed fields carry the cap and current overage in integer cents so a script can compute "how much to raise" without parsing prose. No Retry-After: the cap is a deliberate customer budget, not back-pressure.`,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Get the status of a fresh runtime-configuration restart.
   * Returns the durable scheduler handoff state for a fresh restart.
   * `completed` means the replacement operation finished successfully;
   * `failed` means the durable handoff exhausted its retry budget. A
   * failure_reason is a stable, safe category and does not expose internal
   * error details.
   *
   * @returns RuntimeConfigRestartStatusResponse Current durable restart status.
   * @throws ApiError
   */
  public static getRuntimeConfigRestartStatus({
    slug,
    wakeId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Wake ID returned by POST /v1/apps/{slug}/restart?fresh=true.
     */
    wakeId: string,
  }): CancelablePromise<RuntimeConfigRestartStatusResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/runtime-config-restarts/{wake_id}',
      path: {
        'slug': slug,
        'wake_id': wakeId,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Schedule capacity restoration ahead of a demand window.
   * Persists a temporary prewarm intent. The scheduler claims it during the
   * platform's lead time (currently 60 seconds before wake_at), restores
   * up to count instances through the normal admission gates, and never
   * changes the app's permanent min_instances floor.
   *
   * @returns PrewarmIntentResponse Prewarm intent accepted.
   * @throws ApiError
   */
  public static createPrewarm({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: PrewarmRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<PrewarmIntentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/prewarm',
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
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * List scheduled and completed prewarm intents.
   * @returns PrewarmIntentResponse Prewarm intents ordered by demand-window start.
   * @throws ApiError
   */
  public static listPrewarms({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<Array<PrewarmIntentResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/prewarms',
      path: {
        'slug': slug,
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
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * Cancel a pending prewarm intent.
   * @returns void
   * @throws ApiError
   */
  public static cancelPrewarm({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Prewarm intent UUID.
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/prewarms/{id}',
      path: {
        'slug': slug,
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
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * Purge cached responses for an app.
   * Records a durable response-cache purge request for every gateway and
   * the optional distributed cache tier. Gateways replay missed requests;
   * `GET /v1/apps/{slug}/policy/status` reports convergence in `response_cache`.
   * The optional path glob limits the purge to
   * matching normalized request paths. The optional tag limits it to
   * responses carrying that Cache-Tag. Path and tag are mutually exclusive;
   * omit both to purge the complete app cache.
   *
   * @returns void
   * @throws ApiError
   */
  public static purgeAppCache({
    slug,
    path,
    tag,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Optional normalized request path glob (for example `/products*`).
     */
    path?: string,
    /**
     * Optional cache tag (for example `product:42`); cannot be combined with path.
     */
    tag?: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/cache',
      path: {
        'slug': slug,
      },
      query: {
        'path': path,
        'tag': tag,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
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
   * Rename an app.
   * @returns AppResponse The renamed app.
   * @throws ApiError
   */
  public static renameApp({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Rename payload — the new slug. See RenameAppRequest.
     */
    requestBody: RenameAppRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<AppResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/rename',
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
        409: `code: app_rename_failed — slug taken by another live app, or DB unique violation.`,
      },
    });
  }
  /**
   * Stream app logs (SSE).
   * Server-Sent Events stream of instance logs. NOTE: this endpoint is
   * currently mounted behind `s.authLimited` and is documented here for
   * reference; the dashboard and CLI also consume it directly.
   *
   * Two modes share this URL:
   *
   * - **Snapshot (default)** — `?follow=0` replays the retained entries
   * from each live instance and closes with `event: end`. This is the
   * mode used by `gregale logs` for a finite command that can be piped
   * into other tools.
   *
   * - **Live** — `?follow=1` holds the connection open and streams new
   * entries from the per-instance ring buffer. The stream terminates
   * with `event: end` when the backstop fires (10 minutes idle), the
   * scheduler returns NotFound (parked app), or the connection closes.
   *
   * - **Archive (`?archive=1`)** — fetches a single day's
   * per-instance log batch from the S3 bucket the API shipper
   * writes into. `?instance=<id>` selects the Firecracker instance
   * id; `?date=YYYY-MM-DD` selects the day. The response is the
   * same SSE shape as the live stream (`event: log` per line,
   * `event: end` terminal with `archive_complete` /
   * `archive_missing` / `archive_degraded` reasons) so the SDK
   * decoder treats the two paths interchangeably. Archive is
   * gated by `Plan.LogArchiveEnabled()` — Free customers receive a
   * one-day archive window. The per-plan retention cap (Free 1d /
   * Hobby 7d / Pro 30d / Scale 90d) refuses `?date=` values
   * outside the window with 403 + `log_archive_retention_exceeded`.
   *
   * Each `event: log` payload preserves the original `line`. When that
   * line is a valid JSON object with a recognized `level` or `severity`
   * field, the server adds a canonical `level` value (`info`, `warn`, or
   * `error`); plain-text and unclassified lines omit the field.
   *
   * @returns any A text/event-stream of structured log lines, terminated by an empty SSE frame when the connection closes.
   * @throws ApiError
   */
  public static streamAppLogs({
    slug,
    follow = 0,
    grep,
    since,
    level,
    archive = 0,
    instance,
    date,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * If 1, hold the connection open and stream new entries; if 0 (default), replay the retained page and close.
     */
    follow?: 0 | 1,
    /**
     * Substring filter applied to each log line.
     */
    grep?: string,
    /**
     * RFC3339 lower-bound on the line timestamp.
     */
    since?: string,
    /**
     * Severity floor: returns lines at this level or higher, so `warn` returns warn and error lines and `info` returns info, warn and error lines. A line's level comes from its structured `level` field (info, warn, or error) surfaced in each matching log event, or from common line markers when the line has no structured level; lines with no recognisable level are omitted whenever a level is set. Empty = no level filter. The CLI and the API handler both validate against the same enum (api.IsValidLogLevel); an unknown value short-circuits with an SSE error frame carrying code invalid_level.
     *
     */
    level?: 'info' | 'warn' | 'error',
    /**
     * If 1, serve archived logs from S3 instead of the live ring buffer. Requires `instance=<id>` and `date=YYYY-MM-DD`. Gated by `Plan.LogArchiveEnabled()` — Free plans have a one-day archive window. The per-plan retention cap (Free 1d / Hobby 7d / Pro 30d / Scale 90d) refuses `date=` values outside the window.
     *
     */
    archive?: 0 | 1,
    /**
     * Required when `archive=1`. The Firecracker instance id to read archived logs from (matches the `instance_id` field in the live SSE frames).
     *
     */
    instance?: string,
    /**
     * Required when `archive=1`. The day to read in YYYY-MM-DD UTC. Must be inside the per-plan retention cap (Free 1d / Hobby 7d / Pro 30d / Scale 90d) — outside values return 403 + `log_archive_retention_exceeded`. Future dates are refused with the same code.
     *
     */
    date?: string,
  }): CancelablePromise<any> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/logs',
      path: {
        'slug': slug,
      },
      query: {
        'follow': follow,
        'grep': grep,
        'since': since,
        'level': level,
        'archive': archive,
        'instance': instance,
        'date': date,
      },
      errors: {
        401: `code: unauthorized`,
        402: `Plan does not include log archive read-back. This response is reserved for plans without archive entitlement.`,
        403: `Log archive retention cap exceeded; \`?date=\` is outside the per-plan window.`,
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
   * Read scaling settings and their revision.
   * Requires read access. Named environments must have a materialized workload revision.
   * @returns AppScalingSnapshot Current desired configuration; does not imply running instance convergence.
   * @throws ApiError
   */
  public static getAppScaling({
    slug,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Named project environment; omit for the default app.
     */
    environment?: string,
  }): CancelablePromise<AppScalingSnapshot> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/scaling',
      path: {
        'slug': slug,
      },
      query: {
        'environment': environment,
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
   * Commit reviewed scaling settings with a recoverable request ID.
   * Requires deploy:write and the same MFA, plan and capacity admission as app settings updates.
   * The expected app UUID and revision are checked under the write lock. Default revisions advance for
   * every accepted request and for legacy changes to RAM, CPU, concurrency or min instances.
   * Named environments use their workload revision, including no-op revision semantics.
   * Settings and the receipt commit atomically. Reuse request_id with the exact original
   * body after an interruption to recover the original receipt even after later writes.
   * Changing the body under an accepted ID returns scaling_request_conflict; a stale
   * revision returns scaling_revision_conflict. Receipts survive until the app is purged.
   * Named production and protected environments require their existing approved workflow.
   * A receipt confirms desired configuration only; named settings require a subsequent
   * deployment, and default settings do not prove guest readiness or replica convergence.
   *
   * @returns AppScalingReceipt Original durable configuration receipt, including on replay.
   * @throws ApiError
   */
  public static applyAppScaling({
    slug,
    requestBody,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Reviewed scaling fields and the revision and request identity to preserve on retry.
     */
    requestBody: ApplyAppScalingRequest,
    /**
     * Named project environment; omit for the default app.
     */
    environment?: string,
  }): CancelablePromise<AppScalingReceipt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/scaling',
      path: {
        'slug': slug,
      },
      query: {
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `Write permission, MFA, capability or plan admission denied.`,
        404: `code: not_found`,
        409: `Scaling revision or serving deployment changed, request ID reused, or environment protected.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Commit outcome uncertain; recover or retry the original request ID and body.`,
      },
    });
  }
  /**
   * Recover a scaling configuration receipt without performing a write.
   * Requires current read access to the app and selected environment. Receipt settings may have been superseded; read the current revision separately.
   * @returns AppScalingReceipt Original durable configuration receipt.
   * @throws ApiError
   */
  public static getAppScalingReceipt({
    slug,
    requestId,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Original scaling request UUID.
     */
    requestId: string,
    /**
     * Environment of the original scaling request; omit to recover a default-app request.
     */
    environment?: string,
  }): CancelablePromise<AppScalingReceipt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/scaling/requests/{request_id}',
      path: {
        'slug': slug,
        'request_id': requestId,
      },
      query: {
        'environment': environment,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
   * Stop serving a standalone app's non-production scope.
   * Cancels the scope's in-flight deployments and stops its live ones,
   * so its URL stops answering and its instances drain. The scope's
   * variables, secrets and policies stay; a later deploy to it serves
   * again. Stopping a scope with nothing serving returns zero counts.
   * Production is refused with 422 (app_scope_production), and an app in
   * a project with 409 (app_scope_in_project): its environments are
   * deleted instead.
   *
   * @returns StopAppScopeResponse The stopped scope.
   * @throws ApiError
   */
  public static stopAppScope({
    slug,
    environment,
  }: {
    /**
     * Slug of a standalone app.
     */
    slug: string,
    /**
     * The non-production scope to stop, e.g. staging.
     */
    environment: string,
  }): CancelablePromise<StopAppScopeResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/environments/{environment}/stop',
      path: {
        'slug': slug,
        'environment': environment,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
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
   * Read the app's saved API regression suite.
   * @returns APISandboxSuiteResponse Saved suite configuration.
   * @throws ApiError
   */
  public static getApiSandboxSuite({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<APISandboxSuiteResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/api-sandbox-suite',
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
   * Save the app's API regression suite.
   * Choose up to five scenarios from this app's library. Their order controls the run order. An empty list clears the selection.
   * @returns APISandboxSuiteResponse Updated suite configuration.
   * @throws ApiError
   */
  public static putApiSandboxSuite({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: APISandboxSuiteSaveRequest,
  }): CancelablePromise<APISandboxSuiteResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/api-sandbox-suite',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * List reusable sandbox scenarios for this app.
   * @returns APISandboxScenarioLibraryResponse Names and current revisions of app library scenarios.
   * @throws ApiError
   */
  public static listApiSandboxLibraryScenarios({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<APISandboxScenarioLibraryResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/api-sandbox-scenarios',
      path: {
        'slug': slug,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Read a reusable sandbox scenario and its private provenance.
   * @returns APISandboxLibraryScenario Current scenario definition.
   * @throws ApiError
   */
  public static getApiSandboxLibraryScenario({
    slug,
    scenario,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stable, app-scoped scenario UUID.
     */
    scenario: string,
  }): CancelablePromise<APISandboxLibraryScenario> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/api-sandbox-scenarios/{scenario}',
      path: {
        'slug': slug,
        'scenario': scenario,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Save a reusable sandbox scenario.
   * Use a new UUID and an empty expected_revision to create, or the existing UUID and current revision to edit. A Debugger source request can be supplied when creating. Names are unique within the app.
   * @returns APISandboxLibraryScenario Saved scenario and its current revision.
   * @throws ApiError
   */
  public static putApiSandboxLibraryScenario({
    slug,
    scenario,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stable, app-scoped scenario UUID.
     */
    scenario: string,
    requestBody: APISandboxLibraryScenarioSaveRequest,
  }): CancelablePromise<APISandboxLibraryScenario> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/api-sandbox-scenarios/{scenario}',
      path: {
        'slug': slug,
        'scenario': scenario,
      },
      body: requestBody,
      mediaType: 'application/json',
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Remove a scenario from the app's library.
   * @returns void
   * @throws ApiError
   */
  public static deleteApiSandboxLibraryScenario({
    slug,
    scenario,
    expectedRevision,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stable, app-scoped scenario UUID.
     */
    scenario: string,
    /**
     * Latest scenario revision required to delete the saved scenario.
     */
    expectedRevision: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/api-sandbox-scenarios/{scenario}',
      path: {
        'slug': slug,
        'scenario': scenario,
      },
      query: {
        'expected_revision': expectedRevision,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Account-wide per-app metrics rollup.
   * One call replaces N per-app `/v1/apps/{slug}/metrics` calls. Returns the same `AppMetricsResponse` shape
   * per app, keyed by `app_slug`, so the dashboard can render
   * all apps on a single page without a per-app fan-out.
   *
   * Range is the closed vocabulary from the per-app endpoint:
   * `5m` (default) | `15m` | `1h` | `6h` | `24h` | `7d` | `15d`.
   * Prometheus failure short-circuits the entire response
   * (never partial-populated) and emits `source:
   * "degraded: <reason>"` with zeroed `apps`, matching the
   * per-app contract exactly.
   *
   * PromQL cost: 6 round-trips regardless of N apps (vs. 7N
   * for the naive per-app loop)
   * and `Client.QueryBuckets`. This rollup exposes the same
   * Hobby+ signals as the per-app endpoint, so Free accounts
   * receive 402.
   *
   * @returns AppsMetricsResponse The rollup.
   * @throws ApiError
   */
  public static getAppsMetrics({
    range = '5m',
  }: {
    /**
     * Time window applied to every per-app rollup row. Default `5m`.
     */
    range?: '5m' | '15m' | '1h' | '6h' | '24h' | '7d' | '15d',
  }): CancelablePromise<AppsMetricsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/metrics',
      query: {
        'range': range,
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
   * List the canonical wake-timeline frames for one wake.
   * Oldest-first (forward narrative). Returns every typed
   * `wake.*` events row for the given wake_id: queue_accepted
   * → admitted → boot_started → boot_completed →
   * readiness_200 → proxy_first_byte. Build and deploy
   * failures (`wake.build_failed`, `wake.deploy_failed`,
   * `wake.boot_failed`) are joined in alongside the success
   * path so a single GET shows the whole lifecycle.
   *
   * When an attempted restore falls back to a successful cold boot
   * because the application's `after_restore` callback failed, the
   * `wake.boot_completed` payload includes
   * `data.restore_fallback_reason: after_restore_failed`. The field is
   * absent on other wakes. This reason never contains callback URLs,
   * response bodies, or raw error text.
   *
   * For `wake.proxy_first_byte`, `data.latency_ms` is measured from
   * request/queue acceptance through the first upstream byte. New rows
   * also include `data.proxy_latency_ms` for the final bridge hop. Rows
   * written before this contract correction contain the former
   * proxy-only value in `latency_ms` and omit `proxy_latency_ms`.
   * Gateway rows may also include `data.gateway_phases_ms`, a per-wake
   * map of integer-millisecond durations for `pre_admission`,
   * `scheduler_wake`, `target_publication`, `post_publication`, and
   * `internal_proxy`. This keeps phase attribution joinable to one
   * `wake_id` without adding wake IDs as metric labels.
   *
   * The endpoint is a sub-resource of `/v1/apps/{slug}`;
   * auth and rate-limit share the per-app budget with
   * logs/metrics/wake. Cross-account access 404s the
   * same way unknown slugs do (forge-proof: every row's
   * `data.app_id` is verified to match the resolved app).
   * Wake narratives are a Hobby+ observability surface; Free
   * accounts receive 402 before slug or wake lookup.
   *
   * @returns WakeTimelineResponse Wake-timeline frames.
   * @throws ApiError
   */
  public static listWakeTimeline({
    slug,
    wakeId,
    since,
    limit = 200,
    pagination,
    cursor,
  }: {
    /**
     * App slug (lowercase, kebab-case; per-account unique).
     */
    slug: string,
    /**
     * The per-wake correlation handle minted by the scheduler
     * engine (UUID v4 in production). The endpoint returns
     * every `wake.*` events row whose `data.wake_id`
     * matches — the partial index `events_wake_id_idx` serves the read in O(frames)
     * regardless of the events table size.
     *
     */
    wakeId: string,
    /**
     * Exclusive at > since lower bound (RFC3339). Omission reads from retained history. keyset_v1 normalizes to UTC/PostgreSQL microseconds.
     */
    since?: string,
    /**
     * Max frames to return. Values outside 1..1000 are rejected.
     */
    limit?: number,
    /**
     * Opt in to app-scoped timestamp/event-ID keyset pagination. Omit for the unchanged legacy timestamp-hint contract.
     */
    pagination?: 'keyset_v1',
    /**
     * Opaque page.next_cursor from keyset_v1. Requires pagination=keyset_v1 and the same account, immutable app, wake, normalized since and limit. Selection data, not authorization; pages are live retained reads, not a snapshot.
     */
    cursor?: string,
  }): CancelablePromise<WakeTimelineResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/wakes/{wake_id}/timeline',
      path: {
        'slug': slug,
        'wake_id': wakeId,
      },
      query: {
        'since': since,
        'limit': limit,
        'pagination': pagination,
        'cursor': cursor,
      },
      errors: {
        400: `Malformed query parameter on the wake-timeline read — \`since\` not RFC 3339 or \`limit\` out of range.`,
        401: `code: unauthorized`,
        402: `code: plan_per_app_metrics_not_allowed — the account plan does not include per-app metrics or wake narratives; upgrade to Hobby or above.`,
        404: `No such app (slug) or wake_id is unknown.`,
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
   * Read a bounded page of app resource metadata.
   * Requires apps:read and current application access. App-bound readers may
   * inspect only their immutable app. This is metadata access: object data,
   * database connections, credentials and lifecycle operations retain their
   * own permissions. Counts and offsets are filtered by app, kind and exact
   * scope in the native catalog before pagination. Resource capability flags
   * still apply. Domains and crons are app-wide; omit environment for them.
   * Pages are individual read snapshots; concurrent changes may move offsets.
   * Metadata state does not establish runtime readiness or connectivity.
   * No provider calls, probes, reservations or writes are performed.
   *
   * @returns AppResourceInventoryResponse Filtered resource metadata and explicit continuation evidence.
   * @throws ApiError
   */
  public static getAppResourceInventory({
    slug,
    kind,
    environment,
    limit = 20,
    offset,
  }: {
    /**
     * Application whose resource references are requested.
     */
    slug: string,
    /**
     * One metadata collection within the selected application.
     */
    kind: 'domains' | 'crons' | 'buckets' | 'storage_bindings' | 'databases',
    /**
     * Exact named environment in the app project; omit for default-scope inventory.
     */
    environment?: string,
    /**
     * Maximum metadata entries in this backend page.
     */
    limit?: number,
    /**
     * Offset within the selected app, resource kind and scope only.
     */
    offset?: number,
  }): CancelablePromise<AppResourceInventoryResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/resource-inventory',
      path: {
        'slug': slug,
      },
      query: {
        'kind': kind,
        'environment': environment,
        'limit': limit,
        'offset': offset,
      },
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
   * Preview authorization for an application operation without writing intent.
   * Requires application read or deployment scope and current application access.
   * Evaluates the target operation's native scope, organization role and release
   * policy. Authorization is a snapshot; admission remains unknown when exact
   * request validation, quotas, approval or runtime capacity need apply-time checks.
   * This endpoint creates no plan, approval, reservation or customer intent.
   *
   * @returns AppOperationPreview Native authorization snapshot and explicit admission limitations.
   * @throws ApiError
   */
  public static getAppOperationPreview({
    slug,
    operation,
    environment,
  }: {
    /**
     * Application slug to inspect.
     */
    slug: string,
    /**
     * Native application operation whose current authorization is inspected.
     */
    operation: 'deploy' | 'restart' | 'scale' | 'env_change',
    /**
     * Named environment in the application's project; omit for default scope.
     */
    environment?: string,
  }): CancelablePromise<AppOperationPreview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/operation-preview',
      path: {
        'slug': slug,
      },
      query: {
        'operation': operation,
        'environment': environment,
      },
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
   * Explain blockers and recovery for an app verification receipt
   * @returns BindingVerificationRunDiagnostics App receipt diagnostics. Read-only public observations and suggested recovery; grants no admission or activation authority.
   * @throws ApiError
   */
  public static getBindingVerificationRunDiagnostics({
    slug,
    run,
  }: {
    /**
     * Slug of the app for diagnosing an app binding verification receipt.
     */
    slug: string,
    /**
     * Verification receipt UUID for diagnosing an app binding verification receipt.
     */
    run: string,
  }): CancelablePromise<BindingVerificationRunDiagnostics> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/bindings/verification-runs/{run}/diagnostics',
      path: {
        'slug': slug,
        'run': run,
      },
      errors: {
        400: `App receipt diagnostics. Invalid receipt UUID.`,
        403: `App receipt diagnostics. Read access to every reviewed binding domain is required.`,
        404: `App receipt diagnostics. No owned receipt was found.`,
        503: `App receipt diagnostics. Receipt metadata could not be read.`,
      },
    });
  }
  /**
   * Review app binding verification selection and consent without admitting work
   * @returns BindingVerificationReview App verification review. Server plan, blockers, required consent and opaque review digests. Ready means the plan is available; it is not verification evidence.
   * @throws ApiError
   */
  public static reviewBindingVerification({
    slug,
    requestBody,
  }: {
    /**
     * Slug of the app for reviewing an app binding plan before admitting work.
     */
    slug: string,
    requestBody: ReviewBindingVerificationRequest,
  }): CancelablePromise<BindingVerificationReview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/bindings/verification-runs/review',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        403: `App verification review. Read access to every reviewed binding domain is required.`,
        409: `App verification review. The selected deployment, policy or prepared manifest changed.`,
        503: `App verification review. A complete review could not be read.`,
      },
    });
  }
  /**
   * Atomically admit one frozen step or return its previously recorded resource.
   * @returns BindingVerificationRunStep Durable receipt with original identity and deadline.
   * @throws ApiError
   */
  public static admitBindingVerificationRunStep({
    slug,
    run,
    step,
  }: {
    /**
     * Slug of the app for admitting one frozen app verification step.
     */
    slug: string,
    /**
     * Verification receipt UUID for admitting one frozen app verification step.
     */
    run: string,
    /**
     * Frozen step index selected for admission within this app receipt.
     */
    step: number,
  }): CancelablePromise<BindingVerificationRunStep> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/bindings/verification-runs/{run}/steps/{step}/admit',
      path: {
        'slug': slug,
        'run': run,
        'step': step,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Complete only after fresh server-side policy preflight.
   * @returns BindingVerificationRun App receipt completion. Durable receipt with original identity and deadline.
   * @throws ApiError
   */
  public static completeBindingVerificationRun({
    slug,
    run,
  }: {
    /**
     * Slug of the app for finalizing an app verification receipt.
     */
    slug: string,
    /**
     * Verification receipt UUID for finalizing an app verification receipt.
     */
    run: string,
  }): CancelablePromise<BindingVerificationRun> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/bindings/verification-runs/{run}/complete',
      path: {
        'slug': slug,
        'run': run,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Confirm the original review without extending deadlines or replacing work.
   * @returns BindingVerificationRun App receipt reconciliation. Durable receipt with original identity and deadline.
   * @throws ApiError
   */
  public static resumeBindingVerificationRun({
    slug,
    run,
  }: {
    /**
     * Slug of the app for reconciling unfinished app verification work.
     */
    slug: string,
    /**
     * Verification receipt UUID for reconciling unfinished app verification work.
     */
    run: string,
  }): CancelablePromise<BindingVerificationRun> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/bindings/verification-runs/{run}/resume',
      path: {
        'slug': slug,
        'run': run,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Observe the original plan and current owned or reused resource status.
   * @returns BindingVerificationRun App receipt status. Durable receipt with original identity and deadline.
   * @throws ApiError
   */
  public static getBindingVerificationRun({
    slug,
    run,
  }: {
    /**
     * Slug of the app for inspecting or cancelling an app verification receipt.
     */
    slug: string,
    /**
     * Verification receipt UUID for inspecting or cancelling an app verification receipt.
     */
    run: string,
  }): CancelablePromise<BindingVerificationRun> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/bindings/verification-runs/{run}',
      path: {
        'slug': slug,
        'run': run,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Block admissions and cancel only unfinished work owned by this run.
   * @returns BindingVerificationRun App receipt cancellation. Durable receipt with original identity and deadline.
   * @throws ApiError
   */
  public static cancelBindingVerificationRun({
    slug,
    run,
  }: {
    /**
     * Slug of the app for inspecting or cancelling an app verification receipt.
     */
    slug: string,
    /**
     * Verification receipt UUID for inspecting or cancelling an app verification receipt.
     */
    run: string,
  }): CancelablePromise<BindingVerificationRun> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/bindings/verification-runs/{run}',
      path: {
        'slug': slug,
        'run': run,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * List retained app binding verification receipt summaries
   * App receipt discovery. Newest first with creation-time and UUID keyset pagination. Reuse filters with next_cursor. observed_at freezes the expiry cutoff; recorded state may change between pages. Listings grant no admission or release authority.
   * @returns BindingVerificationRunList App receipt discovery. Bounded retained receipt summaries; not a permanent history or proof of current qualification.
   * @throws ApiError
   */
  public static listBindingVerificationRuns({
    slug,
    limit = 20,
    cursor,
    deploymentId,
    status,
    scope,
    includeMembers = false,
  }: {
    /**
     * Slug of the app for discovering or creating app verification receipts.
     */
    slug: string,
    /**
     * Maximum retained app verification receipts returned on this page.
     */
    limit?: number,
    /**
     * Opaque continuation cursor from the previous app verification receipt page.
     */
    cursor?: string,
    /**
     * Restrict retained app verification receipts to this exact deployment UUID.
     */
    deploymentId?: string,
    /**
     * Restrict app verification receipt discovery to this effective retained status.
     */
    status?: 'pending' | 'passed' | 'cancelled' | 'expired',
    /**
     * Only app receipts whose frozen binding scope matches this value are returned.
     */
    scope?: string,
    /**
     * Include app receipts created as members of project verification graphs.
     */
    includeMembers?: boolean,
  }): CancelablePromise<BindingVerificationRunList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/bindings/verification-runs',
      path: {
        'slug': slug,
      },
      query: {
        'limit': limit,
        'cursor': cursor,
        'deployment_id': deploymentId,
        'status': status,
        'scope': scope,
        'include_members': includeMembers,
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
      },
    });
  }
  /**
   * Create a reviewed fixed-deadline single-app verification receipt.
   * @returns BindingVerificationRun App receipt creation. Durable receipt with original identity and deadline.
   * @throws ApiError
   */
  public static createBindingVerificationRun({
    slug,
    requestBody,
  }: {
    /**
     * Slug of the app for discovering or creating app verification receipts.
     */
    slug: string,
    requestBody: CreateBindingVerificationRunRequest,
  }): CancelablePromise<BindingVerificationRun> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/bindings/verification-runs',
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
   * Observe exact-deployment queue completion evidence.
   * @returns QueueBindingCanary Current evidence; an in-flight handler may finish after cancellation.
   * @throws ApiError
   */
  public static getQueueBindingCanary({
    slug,
    canary,
  }: {
    /**
     * Slug of the app for inspecting or cancelling an existing queue completion canary.
     */
    slug: string,
    /**
     * Identifier of the push queue completion canary selected for inspection or cancellation.
     */
    canary: string,
  }): CancelablePromise<QueueBindingCanary> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/bindings/queue-canaries/{canary}',
      path: {
        'slug': slug,
        'canary': canary,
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
      },
    });
  }
  /**
   * Cancel the canary and revoke its evidence.
   * @returns QueueBindingCanary Queue canary cancellation. Current evidence; an in-flight handler may finish after cancellation.
   * @throws ApiError
   */
  public static cancelQueueBindingCanary({
    slug,
    canary,
  }: {
    /**
     * Slug of the app for inspecting or cancelling an existing queue completion canary.
     */
    slug: string,
    /**
     * Identifier of the push queue completion canary selected for inspection or cancellation.
     */
    canary: string,
  }): CancelablePromise<QueueBindingCanary> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/bindings/queue-canaries/{canary}',
      path: {
        'slug': slug,
        'canary': canary,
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
      },
    });
  }
  /**
   * Publish one explicitly consented safe message through a push queue binding.
   * Requires a live pinned deployment declaring this binding in GREGALE_QUEUE_CANARY_BINDINGS. Uses normal queue and runtime capacity; no traffic change.
   * @returns QueueBindingCanary Published canary; publication does not prove delivery or handler completion.
   * @throws ApiError
   */
  public static createQueueBindingCanary({
    slug,
    requestBody,
  }: {
    /**
     * Slug of the app for publishing a consented push queue completion canary.
     */
    slug: string,
    requestBody: CreateQueueBindingCanaryRequest,
  }): CancelablePromise<QueueBindingCanary> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/bindings/queue-canaries',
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
   * Replace release policy with explicit per-binding queue readiness requirements.
   * Requires deploy:write or admin and completed MFA. queue_requirements is
   * explicit, including an empty object to clear it. Names select one shared
   * or selected-environment push binding; consumer_readiness requires a
   * confirmed queue environment and an enabled, active, healthy scheduler
   * consumer with a poll at most thirty seconds old. Missing, ambiguous,
   * disabled, external pull, unobserved or
   * stale consumers block. Connectivity and message delivery remain
   * unverified; passed readiness policies retain partial coverage. Unlisted
   * queues retain strict unsupported coverage. Existing storage requirements
   * must be explicitly retained or cleared. Policy and queue facts, and poll
   * expiry, are checked at the traffic write. This call sends no messages and
   * performs no probes. Older servers return 404 before mutation.
   *
   * @returns BindingReleasePolicy Saved policy with explicit queue requirements and incremented revision.
   * @throws ApiError
   */
  public static setQueueBindingReleasePolicy({
    slug,
    requestBody,
    scope = 'default',
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SetQueueBindingReleasePolicyRequest,
    /**
     * Deployment scope whose queue release requirements will be replaced. Omit for default.
     */
    scope?: string,
  }): CancelablePromise<BindingReleasePolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/bindings/release-policy-with-queues',
      path: {
        'slug': slug,
      },
      query: {
        'scope': scope,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
}
