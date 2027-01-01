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
import type { AppChangeTimelineResponse } from '../models/AppChangeTimelineResponse.js';
import type { AppErrorRequestsResponse } from '../models/AppErrorRequestsResponse.js';
import type { AppErrorSampleResponse } from '../models/AppErrorSampleResponse.js';
import type { AppErrorsSummaryResponse } from '../models/AppErrorsSummaryResponse.js';
import type { AppForkExecListResponse } from '../models/AppForkExecListResponse.js';
import type { AppForkExecResponse } from '../models/AppForkExecResponse.js';
import type { AppForkListResponse } from '../models/AppForkListResponse.js';
import type { AppForkResponse } from '../models/AppForkResponse.js';
import type { AppHealthHistoryPage } from '../models/AppHealthHistoryPage.js';
import type { AppHealthResponse } from '../models/AppHealthResponse.js';
import type { ApplyAppScalingRequest } from '../models/ApplyAppScalingRequest.js';
import type { AppMetricsResponse } from '../models/AppMetricsResponse.js';
import type { AppOperationalSummary } from '../models/AppOperationalSummary.js';
import type { AppOperationPreview } from '../models/AppOperationPreview.js';
import type { AppProtectionResponse } from '../models/AppProtectionResponse.js';
import type { AppReleaseReview } from '../models/AppReleaseReview.js';
import type { AppResourceInventoryResponse } from '../models/AppResourceInventoryResponse.js';
import type { AppResponse } from '../models/AppResponse.js';
import type { AppRestartNotRunningResponse } from '../models/AppRestartNotRunningResponse.js';
import type { AppRestartResponse } from '../models/AppRestartResponse.js';
import type { AppRoutesResponse } from '../models/AppRoutesResponse.js';
import type { ApproveRouteLifecycleRequest } from '../models/ApproveRouteLifecycleRequest.js';
import type { ApproveRouteRemovalRequest } from '../models/ApproveRouteRemovalRequest.js';
import type { AppScalingReceipt } from '../models/AppScalingReceipt.js';
import type { AppScalingSnapshot } from '../models/AppScalingSnapshot.js';
import type { AppSLOResponse } from '../models/AppSLOResponse.js';
import type { AppsMetricsResponse } from '../models/AppsMetricsResponse.js';
import type { AppStreamingStatus } from '../models/AppStreamingStatus.js';
import type { AppUsageSummaryResponse } from '../models/AppUsageSummaryResponse.js';
import type { AppWakeResponse } from '../models/AppWakeResponse.js';
import type { AppWakeTimelineResponse } from '../models/AppWakeTimelineResponse.js';
import type { AutomaticRouteCheck } from '../models/AutomaticRouteCheck.js';
import type { BindingReleasePolicy } from '../models/BindingReleasePolicy.js';
import type { BindingVerificationReview } from '../models/BindingVerificationReview.js';
import type { BindingVerificationRun } from '../models/BindingVerificationRun.js';
import type { BindingVerificationRunDiagnostics } from '../models/BindingVerificationRunDiagnostics.js';
import type { BindingVerificationRunList } from '../models/BindingVerificationRunList.js';
import type { BindingVerificationRunStep } from '../models/BindingVerificationRunStep.js';
import type { BulkIssueActionRequest } from '../models/BulkIssueActionRequest.js';
import type { BulkIssueActionResponse } from '../models/BulkIssueActionResponse.js';
import type { CanaryImpactResponse } from '../models/CanaryImpactResponse.js';
import type { CanaryRouteGate } from '../models/CanaryRouteGate.js';
import type { CheckProfileRegressionRequest } from '../models/CheckProfileRegressionRequest.js';
import type { CheckRouteRequirementsRequest } from '../models/CheckRouteRequirementsRequest.js';
import type { CrashCaptureListResponse } from '../models/CrashCaptureListResponse.js';
import type { CrashCaptureResponse } from '../models/CrashCaptureResponse.js';
import type { CrashSnapshotSettingsRequest } from '../models/CrashSnapshotSettingsRequest.js';
import type { CrashSnapshotSettingsResponse } from '../models/CrashSnapshotSettingsResponse.js';
import type { CreateAppForkExecRequest } from '../models/CreateAppForkExecRequest.js';
import type { CreateAppForkRequest } from '../models/CreateAppForkRequest.js';
import type { CreateAppRequest } from '../models/CreateAppRequest.js';
import type { CreateBindingVerificationRunRequest } from '../models/CreateBindingVerificationRunRequest.js';
import type { CreateDeployTokenRequest } from '../models/CreateDeployTokenRequest.js';
import type { CreateIssueBrowserKeyRequest } from '../models/CreateIssueBrowserKeyRequest.js';
import type { CreateIssueIngestTokenRequest } from '../models/CreateIssueIngestTokenRequest.js';
import type { CreateMigrationCutoverRequest } from '../models/CreateMigrationCutoverRequest.js';
import type { CreateMigrationVerificationRequest } from '../models/CreateMigrationVerificationRequest.js';
import type { CreateNativeIssueTicketRequest } from '../models/CreateNativeIssueTicketRequest.js';
import type { CreateNativeLinearIssueTicketRequest } from '../models/CreateNativeLinearIssueTicketRequest.js';
import type { CreateProfileCaptureRequest } from '../models/CreateProfileCaptureRequest.js';
import type { CreateQueueBindingCanaryRequest } from '../models/CreateQueueBindingCanaryRequest.js';
import type { CreateRouteSplitRequest } from '../models/CreateRouteSplitRequest.js';
import type { CreateSLORequest } from '../models/CreateSLORequest.js';
import type { CreateSyntheticCheckRequest } from '../models/CreateSyntheticCheckRequest.js';
import type { CreateTCPListenerRequest } from '../models/CreateTCPListenerRequest.js';
import type { CreateUDPListenerRequest } from '../models/CreateUDPListenerRequest.js';
import type { CustomMetricListResponse } from '../models/CustomMetricListResponse.js';
import type { CustomMetricRequest } from '../models/CustomMetricRequest.js';
import type { CustomMetricSeriesResponse } from '../models/CustomMetricSeriesResponse.js';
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
import type { DiscoveredRoutesResponse } from '../models/DiscoveredRoutesResponse.js';
import type { EdgeProtectionResponse } from '../models/EdgeProtectionResponse.js';
import type { EnvironmentRouteBudgetReceipt } from '../models/EnvironmentRouteBudgetReceipt.js';
import type { EnvironmentRouteBudgets } from '../models/EnvironmentRouteBudgets.js';
import type { ExecutionPathHistoryResponse } from '../models/ExecutionPathHistoryResponse.js';
import type { GuardedDebugRegressionActionRequest } from '../models/GuardedDebugRegressionActionRequest.js';
import type { IngestIssueBrowserEventsRequest } from '../models/IngestIssueBrowserEventsRequest.js';
import type { Issue } from '../models/Issue.js';
import type { IssueActionRequest } from '../models/IssueActionRequest.js';
import type { IssueBrowserEventsResponse } from '../models/IssueBrowserEventsResponse.js';
import type { IssueBrowserKey } from '../models/IssueBrowserKey.js';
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
import type { IssueTrackerAutoSync } from '../models/IssueTrackerAutoSync.js';
import type { IssueTrackerLinearConnection } from '../models/IssueTrackerLinearConnection.js';
import type { IssueTrackerLink } from '../models/IssueTrackerLink.js';
import type { LabelChange } from '../models/LabelChange.js';
import type { LabelsResponse } from '../models/LabelsResponse.js';
import type { ListDeployTokensResponse } from '../models/ListDeployTokensResponse.js';
import type { ListIssueBrowserKeysResponse } from '../models/ListIssueBrowserKeysResponse.js';
import type { ListIssueBrowserSourceMapsResponse } from '../models/ListIssueBrowserSourceMapsResponse.js';
import type { ListIssueIngestTokensResponse } from '../models/ListIssueIngestTokensResponse.js';
import type { ListIssueSavedViewsResponse } from '../models/ListIssueSavedViewsResponse.js';
import type { ListIssuesResponse } from '../models/ListIssuesResponse.js';
import type { ListIssueTeamsResponse } from '../models/ListIssueTeamsResponse.js';
import type { ListIssueTrackerLinksResponse } from '../models/ListIssueTrackerLinksResponse.js';
import type { ListProfileDeploymentChecksResponse } from '../models/ListProfileDeploymentChecksResponse.js';
import type { ListProfileInvestigationsResponse } from '../models/ListProfileInvestigationsResponse.js';
import type { ListProfilePeriodicMonitorsResponse } from '../models/ListProfilePeriodicMonitorsResponse.js';
import type { MCPToolInsightsResponse } from '../models/MCPToolInsightsResponse.js';
import type { MigrationCutover } from '../models/MigrationCutover.js';
import type { MigrationCutoverActionRequest } from '../models/MigrationCutoverActionRequest.js';
import type { MigrationCutoverList } from '../models/MigrationCutoverList.js';
import type { MigrationVerification } from '../models/MigrationVerification.js';
import type { MigrationVerificationList } from '../models/MigrationVerificationList.js';
import type { NativeIssueTicketResult } from '../models/NativeIssueTicketResult.js';
import type { NativeIssueTrackerStatus } from '../models/NativeIssueTrackerStatus.js';
import type { NativeLinearIssueTrackerStatus } from '../models/NativeLinearIssueTrackerStatus.js';
import type { PreAuthObservationsResponse } from '../models/PreAuthObservationsResponse.js';
import type { PreviewIssueCompoundAlertRequest } from '../models/PreviewIssueCompoundAlertRequest.js';
import type { PreviewIssueLifecycleAlertRequest } from '../models/PreviewIssueLifecycleAlertRequest.js';
import type { PreviewRouteMonitorRequest } from '../models/PreviewRouteMonitorRequest.js';
import type { PrewarmIntentResponse } from '../models/PrewarmIntentResponse.js';
import type { PrewarmRequest } from '../models/PrewarmRequest.js';
import type { Problem } from '../models/Problem.js';
import type { ProfileCanaryHistoryPage } from '../models/ProfileCanaryHistoryPage.js';
import type { ProfileCapture } from '../models/ProfileCapture.js';
import type { ProfileCaptureDiff } from '../models/ProfileCaptureDiff.js';
import type { ProfileCaptureList } from '../models/ProfileCaptureList.js';
import type { ProfileCaptureView } from '../models/ProfileCaptureView.js';
import type { ProfileCompareRequest } from '../models/ProfileCompareRequest.js';
import type { ProfileCompareResponse } from '../models/ProfileCompareResponse.js';
import type { ProfileDeploymentCheck } from '../models/ProfileDeploymentCheck.js';
import type { ProfileDeploymentPolicy } from '../models/ProfileDeploymentPolicy.js';
import type { ProfileHeapResponse } from '../models/ProfileHeapResponse.js';
import type { ProfileInvestigationResponse } from '../models/ProfileInvestigationResponse.js';
import type { ProfileResponse } from '../models/ProfileResponse.js';
import type { PublishIssueBrowserSourceMapsRequest } from '../models/PublishIssueBrowserSourceMapsRequest.js';
import type { PublishIssueSourceMapsRequest } from '../models/PublishIssueSourceMapsRequest.js';
import type { PutIssueSavedViewRequest } from '../models/PutIssueSavedViewRequest.js';
import type { PutIssueTeamRequest } from '../models/PutIssueTeamRequest.js';
import type { PutIssueTrackerLinkRequest } from '../models/PutIssueTrackerLinkRequest.js';
import type { PutVerificationContractRequest } from '../models/PutVerificationContractRequest.js';
import type { QueueBindingCanary } from '../models/QueueBindingCanary.js';
import type { ReleasePerformanceSnapshot } from '../models/ReleasePerformanceSnapshot.js';
import type { ReleasePerformanceSnapshotList } from '../models/ReleasePerformanceSnapshotList.js';
import type { RenameAppRequest } from '../models/RenameAppRequest.js';
import type { RequestAnalyticsResponse } from '../models/RequestAnalyticsResponse.js';
import type { RequestAnalyticsTimeseriesResponse } from '../models/RequestAnalyticsTimeseriesResponse.js';
import type { RequestAuditListResponse } from '../models/RequestAuditListResponse.js';
import type { RequestExecutionPathsResponse } from '../models/RequestExecutionPathsResponse.js';
import type { ResourceStatus } from '../models/ResourceStatus.js';
import type { ReviewBindingVerificationRequest } from '../models/ReviewBindingVerificationRequest.js';
import type { RotateDeployTokenRequest } from '../models/RotateDeployTokenRequest.js';
import type { RotateDeployTokenResponse } from '../models/RotateDeployTokenResponse.js';
import type { RouteAdviceResponse } from '../models/RouteAdviceResponse.js';
import type { RouteAwakeResponse } from '../models/RouteAwakeResponse.js';
import type { RouteCheckHistoryEntry } from '../models/RouteCheckHistoryEntry.js';
import type { RouteCheckHistoryPage } from '../models/RouteCheckHistoryPage.js';
import type { RouteCustomerUsageResponse } from '../models/RouteCustomerUsageResponse.js';
import type { RouteHealthGate } from '../models/RouteHealthGate.js';
import type { RouteHealthHistoryEntry } from '../models/RouteHealthHistoryEntry.js';
import type { RouteHealthHistoryPage } from '../models/RouteHealthHistoryPage.js';
import type { RouteHealthInvestigation } from '../models/RouteHealthInvestigation.js';
import type { RouteHealthReport } from '../models/RouteHealthReport.js';
import type { RouteInsightFixRequest } from '../models/RouteInsightFixRequest.js';
import type { RouteInsightFixResponse } from '../models/RouteInsightFixResponse.js';
import type { RouteInsightsResponse } from '../models/RouteInsightsResponse.js';
import type { RouteLifecycleApproval } from '../models/RouteLifecycleApproval.js';
import type { RouteLifecycleHistoryPage } from '../models/RouteLifecycleHistoryPage.js';
import type { RouteMonitorConfig } from '../models/RouteMonitorConfig.js';
import type { RouteMonitorIncident } from '../models/RouteMonitorIncident.js';
import type { RouteMonitorIncidentPage } from '../models/RouteMonitorIncidentPage.js';
import type { RouteMonitorPreview } from '../models/RouteMonitorPreview.js';
import type { RouteMonitorReport } from '../models/RouteMonitorReport.js';
import type { RoutePolicyApplyRequest } from '../models/RoutePolicyApplyRequest.js';
import type { RoutePolicyApplyResponse } from '../models/RoutePolicyApplyResponse.js';
import type { RoutePolicyPlan } from '../models/RoutePolicyPlan.js';
import type { RoutePolicyPlanRequest } from '../models/RoutePolicyPlanRequest.js';
import type { RoutePolicyReceipt } from '../models/RoutePolicyReceipt.js';
import type { RoutePrioritiesResponse } from '../models/RoutePrioritiesResponse.js';
import type { RouteRegressionEvidence } from '../models/RouteRegressionEvidence.js';
import type { RouteReleaseReview } from '../models/RouteReleaseReview.js';
import type { RouteReleaseReviewSnapshot } from '../models/RouteReleaseReviewSnapshot.js';
import type { RouteReleaseReviewSnapshotPage } from '../models/RouteReleaseReviewSnapshotPage.js';
import type { RouteReleaseReviewWindow } from '../models/RouteReleaseReviewWindow.js';
import type { RouteReleaseTraffic } from '../models/RouteReleaseTraffic.js';
import type { RouteReleaseVerdictSnapshot } from '../models/RouteReleaseVerdictSnapshot.js';
import type { RouteReleaseVerdictSnapshotPage } from '../models/RouteReleaseVerdictSnapshotPage.js';
import type { RouteRemovalApproval } from '../models/RouteRemovalApproval.js';
import type { RouteRemovalCheck } from '../models/RouteRemovalCheck.js';
import type { RouteRemovalPolicy } from '../models/RouteRemovalPolicy.js';
import type { RouteRequirementsCheck } from '../models/RouteRequirementsCheck.js';
import type { RouteResourcesResponse } from '../models/RouteResourcesResponse.js';
import type { RouteSplit } from '../models/RouteSplit.js';
import type { RouteSplitsResponse } from '../models/RouteSplitsResponse.js';
import type { RouteTraffic } from '../models/RouteTraffic.js';
import type { RuntimeConfigRestartStatusResponse } from '../models/RuntimeConfigRestartStatusResponse.js';
import type { RuntimePolicyStatusResponse } from '../models/RuntimePolicyStatusResponse.js';
import type { SavedRouteRequirements } from '../models/SavedRouteRequirements.js';
import type { SaveProfileDeploymentPolicyRequest } from '../models/SaveProfileDeploymentPolicyRequest.js';
import type { SaveProfileInvestigationRequest } from '../models/SaveProfileInvestigationRequest.js';
import type { SaveReleasePerformanceSnapshotRequest } from '../models/SaveReleasePerformanceSnapshotRequest.js';
import type { SaveRouteReleaseReviewRequest } from '../models/SaveRouteReleaseReviewRequest.js';
import type { SaveRouteReleaseVerdictRequest } from '../models/SaveRouteReleaseVerdictRequest.js';
import type { SaveRouteRequirementsRequest } from '../models/SaveRouteRequirementsRequest.js';
import type { ServiceBindingExplanation } from '../models/ServiceBindingExplanation.js';
import type { ServiceWakeAheadResponse } from '../models/ServiceWakeAheadResponse.js';
import type { SetAppProtectionRequest } from '../models/SetAppProtectionRequest.js';
import type { SetBindingReleasePolicyRequest } from '../models/SetBindingReleasePolicyRequest.js';
import type { SetCanaryRouteGateRequest } from '../models/SetCanaryRouteGateRequest.js';
import type { SetEnvironmentRouteBudgetsRequest } from '../models/SetEnvironmentRouteBudgetsRequest.js';
import type { SetObjectStorageBindingReleasePolicyRequest } from '../models/SetObjectStorageBindingReleasePolicyRequest.js';
import type { SetQueueBindingReleasePolicyRequest } from '../models/SetQueueBindingReleasePolicyRequest.js';
import type { SetRouteHealthGateRequest } from '../models/SetRouteHealthGateRequest.js';
import type { SetRouteMonitorRequest } from '../models/SetRouteMonitorRequest.js';
import type { SetRoutePrioritiesRequest } from '../models/SetRoutePrioritiesRequest.js';
import type { SetRouteRemovalPolicyRequest } from '../models/SetRouteRemovalPolicyRequest.js';
import type { SetServiceWakeAheadRequest } from '../models/SetServiceWakeAheadRequest.js';
import type { SidecarTimelineResponse } from '../models/SidecarTimelineResponse.js';
import type { SLOResponse } from '../models/SLOResponse.js';
import type { SlowRoutesResponse } from '../models/SlowRoutesResponse.js';
import type { SourceReviewRequest } from '../models/SourceReviewRequest.js';
import type { SourceReviewResponse } from '../models/SourceReviewResponse.js';
import type { StopAppScopeResponse } from '../models/StopAppScopeResponse.js';
import type { SyntheticCheckResponse } from '../models/SyntheticCheckResponse.js';
import type { TCPListenerResponse } from '../models/TCPListenerResponse.js';
import type { TCPListenerTLSStatusResponse } from '../models/TCPListenerTLSStatusResponse.js';
import type { UDPListenerResponse } from '../models/UDPListenerResponse.js';
import type { UpdateAppRequest } from '../models/UpdateAppRequest.js';
import type { UpdateIssueCompoundAlertPolicyRequest } from '../models/UpdateIssueCompoundAlertPolicyRequest.js';
import type { UpdateIssueFrequencyAlertPolicyRequest } from '../models/UpdateIssueFrequencyAlertPolicyRequest.js';
import type { UpdateIssueImpactAlertPolicyRequest } from '../models/UpdateIssueImpactAlertPolicyRequest.js';
import type { UpdateIssueLifecycleAlertPolicyRequest } from '../models/UpdateIssueLifecycleAlertPolicyRequest.js';
import type { UpdateIssueTrackerAutoSyncRequest } from '../models/UpdateIssueTrackerAutoSyncRequest.js';
import type { UpdateIssueTrackerLinearConnectionRequest } from '../models/UpdateIssueTrackerLinearConnectionRequest.js';
import type { UpdateNativeIssueTrackerStatusRequest } from '../models/UpdateNativeIssueTrackerStatusRequest.js';
import type { UpdateNativeLinearIssueTrackerStatusRequest } from '../models/UpdateNativeLinearIssueTrackerStatusRequest.js';
import type { UpdateSyntheticCheckRequest } from '../models/UpdateSyntheticCheckRequest.js';
import type { UpdateTCPListenerRequest } from '../models/UpdateTCPListenerRequest.js';
import type { UpdateUDPListenerRequest } from '../models/UpdateUDPListenerRequest.js';
import type { VerificationContract } from '../models/VerificationContract.js';
import type { WakeTimelineResponse } from '../models/WakeTimelineResponse.js';
import type { WorkspaceRouteRegressionsResponse } from '../models/WorkspaceRouteRegressionsResponse.js';
import type { CancelablePromise } from '../core/CancelablePromise.js';
import { OpenAPI } from '../core/OpenAPI.js';
import { request as __request } from '../core/request.js';
export class AppsService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * List saved production cutover plans.
   * Return the latest app-owned production switch plans, newest first. Revalidate
   * deployment, configuration and domain binding evidence without starting network
   * probes. Up to twenty plans are retained; terminal plans may be pruned after
   * ninety days. Requires app read scope and MFA.
   *
   * @returns MigrationCutoverList Latest retained plans with current deployment and binding validity.
   * @throws ApiError
   */
  public static listMigrationCutovers({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<MigrationCutoverList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/migration-cutovers',
      path: {
        'slug': slug,
      },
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
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Prepare a production switch without changing traffic.
   * Save a plan for a currently passed default-scope verification. Supply a stable
   * caller UUID, production hostname, previous routing records and TTLs, previous
   * proxy setting and traffic budgets. Reusing an ID returns its original intent;
   * changed intent conflicts. Preparation edits no DNS, domain binding, rollout,
   * default hostname or monitor policy. Connect the domain through the existing
   * domain API before starting checks. Requires deployment write scope, verified
   * email and MFA.
   *
   * @returns MigrationCutover New or replayed immutable production switch plan; traffic remains unchanged.
   * @throws ApiError
   */
  public static createMigrationCutover({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateMigrationCutoverRequest,
  }): CancelablePromise<MigrationCutover> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/migration-cutovers',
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
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Read a saved production cutover plan.
   * Read one saved production switch and its original DNS recovery settings.
   * Changed source verification, deployment configuration or domain binding blocks
   * its evidence. Reads perform no HTTP or DNS probes. Requires app read scope
   * and MFA; a blocked plan retains its previous-provider routing instructions.
   *
   * @returns MigrationCutover Requested plan, saved recovery settings and validity of its evidence.
   * @throws ApiError
   */
  public static getMigrationCutover({
    slug,
    plan,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Identity of the retained production switch to inspect.
     */
    plan: string,
  }): CancelablePromise<MigrationCutover> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/migration-cutovers/{plan}',
      path: {
        'slug': slug,
        'plan': plan,
      },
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
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Start checks, complete a switch or record recovery.
   * start_checks explicitly arms thirty minutes of durable server checks after
   * domain connection and a customer DNS change. Complete performs fresh DNS,
   * trusted TLS and exact deployment response checks through the published Gregale
   * edge, refuses sustained traffic budget violations and requires acknowledgement
   * for limited coverage. Cancel stops checking only. confirm_restored records
   * a customer attestation after manually restoring the saved provider routing,
   * TTL and proxy settings. No action edits external DNS or monitor policies.
   * Requires deployment write scope, verified email and MFA.
   *
   * @returns MigrationCutover Updated cutover progress or customer acknowledgement of manual recovery.
   * @throws ApiError
   */
  public static actOnMigrationCutover({
    slug,
    plan,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Identity of the production switch receiving this explicit action.
     */
    plan: string,
    requestBody: MigrationCutoverActionRequest,
  }): CancelablePromise<MigrationCutover> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/migration-cutovers/{plan}/actions',
      path: {
        'slug': slug,
        'plan': plan,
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
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * List saved migration verification reports.
   * Return the latest twenty app-owned migration reports, newest first.
   * Each report is checked against the current deployment and scoped runtime
   * configuration; changed evidence is blocked. Reading never starts work.
   * Requires app read scope and MFA. Old reports are pruned after thirty
   * days on subsequent creation; no connection values or response bodies
   * are returned.
   *
   * @returns MigrationVerificationList Latest retained migration reports with current validity.
   * @throws ApiError
   */
  public static listMigrationVerifications({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<MigrationVerificationList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/migration-verifications',
      path: {
        'slug': slug,
      },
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
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
        503: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Start a resumable migration verification.
   * Save immutable checks for the current public HTTP deployment with all
   * Gregale traffic. Supply a stable caller-generated UUID to reconcile
   * response loss. Creation queues durable background execution; clients
   * may close while the API worker drives checks. Cold-wake consent permits briefly parking this Gregale
   * app while production remains on the previous provider. One unfinished,
   * run per app, including cancellation/recovery, and a ten-minute checking deadline. Requires deployment
   * write scope, verified email and MFA. Checks select saved environment
   * names; credentials are resolved only inside task guests.
   *
   * @returns MigrationVerification Original or newly saved verification intent and receipt.
   * @throws ApiError
   */
  public static createMigrationVerification({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateMigrationVerificationRequest,
  }): CancelablePromise<MigrationVerification> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/migration-verifications',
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
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Read a migration verification and current configuration validity.
   * Read one owned receipt and re-evaluate deployment/configuration validity.
   * Passed evidence becomes blocked when recorded inputs change. Reads never
   * advance checks, park an app or request a wake. Requires app read scope
   * and MFA. This is the recovery operation after an uncertain advance.
   *
   * @returns MigrationVerification Owned verification status and current evidence validity.
   * @throws ApiError
   */
  public static getMigrationVerification({
    slug,
    run,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Receipt UUID to inspect.
     */
    run: string,
  }): CancelablePromise<MigrationVerification> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/migration-verifications/{run}',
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
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Advance one saved migration verification step.
   * Advance one leased step of an existing migration receipt. Dependency
   * tasks and their IDs commit atomically. Startup and post-wake HTTP checks
   * require a successful exact-deployment gateway response proof. Cold wake
   * waits for zero active instances and a running instance with the saved
   * wake identity. Replays preserve task IDs and wake correlation. The
   * server worker continues pending runs independently of clients and
   * resumes after restart. This operation is an optional compatibility
   * action; clients normally poll GET. Cancelled, expired or invalidated
   * runs stop tasks and restore a service they may have parked before
   * becoming terminal. Recovery retries continue beyond the checking deadline.
   * Requires deployment write scope, verified email and MFA. Changed inputs
   * block qualification; infrastructure errors preserve resumable progress.
   *
   * @returns MigrationVerification Journaled progress after one bounded verification step.
   * @throws ApiError
   */
  public static advanceMigrationVerification({
    slug,
    run,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Receipt UUID to advance.
     */
    run: string,
  }): CancelablePromise<MigrationVerification> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/migration-verifications/{run}/advance',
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
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Cancel saved migration checks and recover a parked service.
   * Persist idempotent cancellation intent. An active worker lease remains
   * fenced until its bounded step ends or the lease expires. No further
   * checks can commit after cancellation. Background cleanup cancels saved
   * tasks and restores the same deployment if this run may have parked it.
   * Status remains pending while cleanup runs; recovery_status describes
   * restoration, supersession by another deployment or an account/security
   * block. A wake notification alone never means service was restored.
   * Completed runs are unchanged. Requires deployment write scope, verified
   * email and MFA; remains available when task admission is disabled.
   *
   * @returns MigrationVerification Saved cancellation intent or the unchanged terminal report.
   * @throws ApiError
   */
  public static cancelMigrationVerification({
    slug,
    run,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Receipt UUID to cancel.
     */
    run: string,
  }): CancelablePromise<MigrationVerification> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/migration-verifications/{run}/cancel',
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
   * Read whether 5xx crash snapshots are on for an app.
   * @returns CrashSnapshotSettingsResponse The app's crash snapshot setting.
   * @throws ApiError
   */
  public static getCrashSnapshotSettings({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<CrashSnapshotSettingsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/crash-snapshots/settings',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * Turn 5xx crash snapshots on or off for an app.
   * When on, the first 5xx answered by one of the app's instances
   * captures that instance's memory, at most one in flight and
   * none within 10 minutes of the last. Pro and Scale only. Answers 501
   * `crash_snapshots_not_enabled` until the operator enables the feature.
   *
   * @returns CrashSnapshotSettingsResponse The saved setting.
   * @throws ApiError
   */
  public static putCrashSnapshotSettings({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CrashSnapshotSettingsRequest,
  }): CancelablePromise<CrashSnapshotSettingsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/crash-snapshots/settings',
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
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * List an app's crash snapshots, newest first.
   * @returns CrashCaptureListResponse The app's crash snapshots.
   * @throws ApiError
   */
  public static listCrashSnapshots({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<CrashCaptureListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/crash-snapshots',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * Capture the app's newest running instance now.
   * Requests a crash snapshot of the app's newest running instance,
   * whether or not 5xx captures are on. Refused with 409
   * `crash_capture_refused` while another capture is in flight, within
   * 10 minutes of the last, or when no instance is running.
   *
   * @returns CrashCaptureResponse Capture requested.
   * @throws ApiError
   */
  public static createCrashSnapshot({
    slug,
    idempotencyKey,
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
  }): CancelablePromise<CrashCaptureResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/crash-snapshots',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * Read one crash snapshot.
   * @returns CrashCaptureResponse The crash snapshot.
   * @throws ApiError
   */
  public static getCrashSnapshot({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Canonical UUID for a crash snapshot.
     */
    id: string,
  }): CancelablePromise<CrashCaptureResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/crash-snapshots/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * Open a ready crash snapshot as a production fork.
   * Creates an fork restored from this capture instead of the
   * deployment's newest snapshot. Same rules as `POST /v1/apps/{slug}/forks`:
   * the key needs `deploy:write` and `secrets:read`, the response carries
   * the one-time `access_token`, and the fork counts against the fork
   * limits. 409 `crash_capture_not_ready` unless the capture is ready and
   * unexpired.
   *
   * @returns AppForkResponse Fork of the crash snapshot admitted and queued.
   * @throws ApiError
   */
  public static forkCrashSnapshot({
    slug,
    id,
    idempotencyKey,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Canonical UUID for a crash snapshot.
     */
    id: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
    requestBody?: CreateAppForkRequest,
  }): CancelablePromise<AppForkResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/crash-snapshots/{id}/fork',
      path: {
        'slug': slug,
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
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * List production forks for an app.
   * Returns the app's production forks, newest first. Answers
   * 501 `app_forks_not_enabled` until the operator enables forks.
   *
   * @returns AppForkListResponse The app's forks, newest first.
   * @throws ApiError
   */
  public static listAppForks({
    slug,
    limit = 100,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Maximum number of forks to return.
     */
    limit?: number,
  }): CancelablePromise<AppForkListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/forks',
      path: {
        'slug': slug,
      },
      query: {
        'limit': limit,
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
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * Fork the app's live deployment into a quarantined debug copy.
   * Queues a production fork: a restore of the app's newest
   * capture of its live deployment into an instance that never serves
   * traffic, cannot reach the network, and is destroyed at its TTL.
   * The fork holds a copy of production memory, secrets included, so
   * the key needs `secrets:read` as well as `deploy:write`, and every
   * create is audited. Pro and Scale only; one active fork per app and
   * two per account. Answers 501 `app_forks_not_enabled` until the
   * operator enables forks.
   *
   * @returns AppForkResponse Fork admitted and queued.
   * @throws ApiError
   */
  public static createAppFork({
    slug,
    idempotencyKey,
    requestBody,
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
    requestBody?: CreateAppForkRequest,
  }): CancelablePromise<AppForkResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/forks',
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
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `An active-fork limit is full (\`app_fork_limit\`, with \`limit\` and \`observed\`), or the app has no live deployment (\`app_fork_unavailable\`).`,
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
   * Read one production fork.
   * @returns AppForkResponse The fork.
   * @throws ApiError
   */
  public static getAppFork({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Canonical UUID for a production fork.
     */
    id: string,
  }): CancelablePromise<AppForkResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/forks/{id}',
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
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * Cancel a production fork.
   * Cancels a queued fork immediately. For a restoring or running fork
   * it records the request; the scheduler destroys the instance. A fork
   * that has already ended is returned unchanged.
   *
   * @returns AppForkResponse Cancellation recorded.
   * @throws ApiError
   */
  public static cancelAppFork({
    slug,
    id,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Canonical UUID for a production fork.
     */
    id: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<AppForkResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/forks/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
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
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * List the commands run in a production fork.
   * Newest first. Output can contain production data, so this needs `secrets:read` as well as `deploy:write`.
   * @returns AppForkExecListResponse The fork's commands.
   * @throws ApiError
   */
  public static listAppForkExecs({
    slug,
    id,
    limit,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Canonical UUID for a production fork.
     */
    id: string,
    /**
     * Maximum number of commands to return (default 100).
     */
    limit?: number,
  }): CancelablePromise<AppForkExecListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/forks/{id}/execs',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'limit': limit,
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
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * Run a command inside a running production fork.
   * Queues one command to run inside the running fork, in the
   * app's working directory and user, with its manifest environment and
   * no secrets. The fork cannot reach the network. Poll the returned
   * command for its exit code and the tail of its output. A command never
   * runs in a serving instance. Needs `secrets:read` as well as
   * `deploy:write`; every request is audited (without its arguments).
   *
   * @returns AppForkExecResponse Command queued.
   * @throws ApiError
   */
  public static createAppForkExec({
    slug,
    id,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Canonical UUID for a production fork.
     */
    id: string,
    requestBody: CreateAppForkExecRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<AppForkExecResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/forks/{id}/execs',
      path: {
        'slug': slug,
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
        404: `code: not_found`,
        409: `The fork is not running, or already has 4 commands pending (\`app_fork_exec_refused\`).`,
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
   * Read one command run in a production fork, with its result.
   * @returns AppForkExecResponse The command.
   * @throws ApiError
   */
  public static getAppForkExec({
    slug,
    id,
    execId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Canonical UUID for a production fork.
     */
    id: string,
    /**
     * Canonical UUID for a fork command.
     */
    execId: string,
  }): CancelablePromise<AppForkExecResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/forks/{id}/execs/{exec_id}',
      path: {
        'slug': slug,
        'id': id,
        'exec_id': execId,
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
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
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
   * List an app's raw TCP listeners.
   * Lists stable public TCP endpoints owned by the app. Each listener
   * forwards its public port to the declared guest port; disabled
   * listeners fail closed at the edge while retaining their public port.
   *
   * @returns TCPListenerResponse The app's TCP listeners.
   * @throws ApiError
   */
  public static listAppTcpListeners({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<Array<TCPListenerResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/tcp-listeners',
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
   * Expose one app port over raw TCP.
   * Creates a TCP listener. Passthrough is enabled immediately; TLS
   * termination starts disabled and requires a verified app-owned domain
   * and an explicitly provisioned edge certificate before enabling.
   * `public_port` is optional; when it
   * is omitted Gregale allocates a free port from the reserved
   * 40000–49999 range. Public ports remain stable across instance wake,
   * migration, and redeployments. `name` and `guest_port` must match an
   * explicitly declared TCP listener in the app manifest. Unnamed
   * declarations use the deterministic name `tcp-<guest_port>`.
   *
   * @returns TCPListenerResponse The created TCP listener.
   * @throws ApiError
   */
  public static createAppTcpListener({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateTCPListenerRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<TCPListenerResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/tcp-listeners',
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
   * Change serving state or TLS policy of an app TCP listener.
   * Supply exactly one of enabled or tls. TLS policy changes atomically disable the endpoint and cancel existing sessions; provision the selected certificate policy before explicitly re-enabling. Disabling retains the stable public port.
   * @returns TCPListenerResponse The updated TCP listener.
   * @throws ApiError
   */
  public static updateAppTcpListener({
    slug,
    name,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Listener name within the app.
     */
    name: string,
    requestBody: UpdateTCPListenerRequest,
  }): CancelablePromise<TCPListenerResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/apps/{slug}/tcp-listeners/{name}',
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
   * Delete an app TCP listener.
   * @returns void
   * @throws ApiError
   */
  public static deleteAppTcpListener({
    slug,
    name,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Listener name within the app.
     */
    name: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/tcp-listeners/{name}',
      path: {
        'slug': slug,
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
   * Read observed edge certificate status for a TCP listener.
   * Returns customer-safe certificate evidence for each observed edge.
   * Missing evidence, evidence at least sixty seconds old, and changed or
   * disabled TLS intent have unknown status. This does not establish fleet
   * coverage, client trust, public routing or guest availability.
   *
   * @returns TCPListenerTLSStatusResponse Certificate evidence from observed edges only.
   * @throws ApiError
   */
  public static appTcpListenerTlsStatus({
    slug,
    name,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * TCP endpoint whose observed certificates are requested.
     */
    name: string,
  }): CancelablePromise<TCPListenerTLSStatusResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/tcp-listeners/{name}/tls-status',
      path: {
        'slug': slug,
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
        503: `Certificate observation storage is unavailable.`,
      },
    });
  }
  /**
   * List an app's public UDP listeners.
   * @returns UDPListenerResponse Stable app-owned datagram endpoints.
   * @throws ApiError
   */
  public static listAppUdpListeners({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<Array<UDPListenerResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/udp-listeners',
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
   * Reserve an app-owned public UDP endpoint.
   * Requires a matching declared UDP workload port. New endpoints start disabled and require an explicit enable request plus the operator's source-CIDR rollout.
   * @returns UDPListenerResponse The reserved disabled UDP endpoint.
   * @throws ApiError
   */
  public static createAppUdpListener({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateUDPListenerRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<UDPListenerResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/udp-listeners',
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
   * Enable or disable a public UDP listener.
   * @returns UDPListenerResponse The UDP endpoint's updated serving state.
   * @throws ApiError
   */
  public static updateAppUdpListener({
    slug,
    name,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UDP workload listener selected for mutation.
     */
    name: string,
    requestBody: UpdateUDPListenerRequest,
  }): CancelablePromise<UDPListenerResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/apps/{slug}/udp-listeners/{name}',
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
   * Delete a public UDP listener.
   * @returns void
   * @throws ApiError
   */
  public static deleteAppUdpListener({
    slug,
    name,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UDP workload listener selected for mutation.
     */
    name: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/udp-listeners/{name}',
      path: {
        'slug': slug,
        'name': name,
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
   * Read a custom metric's history
   * Internal preview, enabled by `FAAS_CUSTOM_METRIC_HISTORY_ENABLED=1`;
   * otherwise 503 `custom_metric_history_unavailable`.
   *
   * Returns the values Prometheus recorded from pushed custom metrics over
   * `range` (`1h`, `6h`, `24h` default, `7d`, `15d`). Only fresh pushes are
   * recorded, so a gap means nothing was pushed then. Prometheus failure
   * returns 200 with `source: "degraded: <reason>"` and null `points`.
   *
   * @returns CustomMetricSeriesResponse The recorded history.
   * @throws ApiError
   */
  public static getCustomMetricSeries({
    slug,
    name,
    range = '24h',
    labels,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The pushed custom metric whose history to read.
     */
    name: string,
    /**
     * History window. Default 24h.
     */
    range?: '1h' | '6h' | '24h' | '7d' | '15d',
    /**
     * One labelled series, by the `key` the metric list returns for it (for example `queue=emails`). Omitted: the metric's aggregate.
     */
    labels?: string,
  }): CancelablePromise<CustomMetricSeriesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/custom-metrics/{name}/series',
      path: {
        'slug': slug,
        'name': name,
      },
      query: {
        'range': range,
        'labels': labels,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Ingest OTLP/HTTP metrics as custom metrics
   * Internal preview, enabled by `FAAS_CUSTOM_METRIC_HISTORY_ENABLED=1`;
   * otherwise 503. Point an OpenTelemetry exporter's metrics endpoint here
   * with a `metrics:write` API key as the bearer token.
   *
   * Accepts an OTLP `ExportMetricsServiceRequest` as `application/x-protobuf`
   * or `application/json` (at most 1 MiB) and answers in the same encoding.
   * Gauges are stored as gauges and cumulative monotonic sums as counters;
   * metric names are lowercased with `.`, `-` and `/` mapped to `_`. Delta
   * or non-monotonic sums, histograms, data points with attributes,
   * negative values, and names beyond the per-app limit are not stored and
   * are reported through `partialSuccess`.
   *
   * @returns any The export was processed; rejected data points are reported in partialSuccess.
   * @throws ApiError
   */
  public static postOtlpMetrics({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: Record<string, any>,
  }): CancelablePromise<Record<string, any>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/otlp/v1/metrics',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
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
   * Show the app's production protection
   * Reports whether the app is enrolled in production protection and the state of each protection object: the availability and latency SLOs, the health check, the account email channel, the alert rules and the availability release gate. The health check is run by the platform without billing its requests. An app created before protection was available reports state none.
   * @returns AppProtectionResponse The app's production protection.
   * @throws ApiError
   */
  public static getAppProtection({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<AppProtectionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/protection',
      path: {
        'slug': slug,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Turn the app's production protection on or off
   * on enrolls the app, including one created before protection was available, and sets up the protection objects after its next live production deploy. off deletes the protection objects the customer has not changed; changed objects, objects a kept alert rule or release gate still uses, and the account email channel stay.
   * @returns AppProtectionResponse The app's production protection after the change.
   * @throws ApiError
   */
  public static setAppProtection({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SetAppProtectionRequest,
  }): CancelablePromise<AppProtectionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/protection',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        404: `code: not_found`,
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
   * Read an app's conditions.
   * Preview (resource-conditions capability). The app's Ready,
   * Progressing and Degraded conditions, derived when read
   * from the same evidence as GET /v1/apps/{slug}/health and never
   * stored. It never wakes or probes a workload. An idle app that scales
   * to zero is Ready=True with reason idle. A terminal condition will not
   * change without a new request. Requires apps:read or admin scope. No
   * MFA required. Cache-Control no-store.
   *
   * @returns ResourceStatus The app's conditions.
   * @returns Problem Missing sign-in or read scope, an app this account does not own, the capability turned off, or the rate limit.
   * @throws ApiError
   */
  public static getAppStatus({
    slug,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Registered app environment whose conditions are read; omit for its default environment.
     */
    environment?: string,
  }): CancelablePromise<ResourceStatus | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/status',
      path: {
        'slug': slug,
      },
      query: {
        'environment': environment,
      },
    });
  }
  /**
   * Set and remove an app's labels.
   * Preview (resource-labels capability). Sets and removes labels in one
   * atomic write and returns every label the app carries after it. The
   * write is idempotent. A result over 32 labels is refused with
   * label_limit_exceeded; an invalid key or value with invalid_label_key
   * or invalid_label_value; a key under gregale.dev/ with
   * reserved_label_key. Emits a resource.labels.changed audit event.
   * Requires apps:deploy or admin scope and MFA. While the capability is
   * on, GET /v1/apps and GET /v1/apps/{slug} include each app's labels,
   * and GET /v1/apps and GET /v1/domains take ?selector=, a Kubernetes
   * label selector such as team=billing,tier in (web,api),!canary (=,
   * ==, !=, key, !key, in, notin; at most 4096 bytes); a domain matches
   * through its app. An invalid selector is a 400
   * invalid_label_selector, and a selector while the capability is off
   * a 403 capability_not_released. These fields join the GA
   * description of those routes when the capability does.
   *
   * @returns LabelsResponse The app's labels after the write.
   * @returns Problem An invalid change, missing sign-in, deploy scope or MFA, an app this account does not own, the capability turned off, or the rate limit.
   * @throws ApiError
   */
  public static updateAppLabels({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: LabelChange,
  }): CancelablePromise<LabelsResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/apps/{slug}/labels',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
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
   * Read an app's change timeline.
   * Internal preview, enabled by `FAAS_CHANGE_TIMELINE_ENABLED=1`;
   * otherwise 403 `change_timeline_unavailable`. Requires apps:read or
   * admin; no MFA required.
   *
   * Merges deployment audit, edge-rule changes, the latest runtime-config
   * change, route incidents, recorded health transitions, and environment
   * and domain activity into one newest-first list. The window defaults to
   * the last 24 hours, `until` is clamped to now, and the window is at most
   * 7 days. At most 200 events are returned (`truncated: true` when more
   * exist). A source that cannot be read is named in `unavailable_sources`
   * and the remaining sources are still returned. Summaries never contain
   * values, credentials, actors, or raw error text.
   *
   * @returns AppChangeTimelineResponse The change timeline; Cache-Control no-store.
   * @returns Problem Invalid window, access denial, or the preview is disabled.
   * @throws ApiError
   */
  public static getAppChangeTimeline({
    slug,
    since,
    until,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Window start (RFC 3339). Defaults to 24 hours before until.
     */
    since?: string,
    /**
     * Window end (RFC 3339), exclusive. Defaults to and is clamped to now.
     */
    until?: string,
  }): CancelablePromise<AppChangeTimelineResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/changes',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
        'until': until,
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
   * Per-tool MCP calls, failures, argument mismatches and estimated compute.
   * Reads the last hour of the app's per-tool MCP telemetry. Execution
   * seconds are converted to GB-seconds at the app's plan RAM + 8 MB, and
   * estimated_millicents is an upper bound at the overage rate: usage
   * inside the plan's included GB-hours costs nothing extra. telemetry is
   * not_observed (with no tools) when the app reported nothing in the
   * window. Available only where MCP tool insights are enabled for the
   * account.
   *
   * @returns MCPToolInsightsResponse Per-tool MCP insights for the last hour.
   * @throws ApiError
   */
  public static getMcpToolInsights({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<MCPToolInsightsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/mcp-tool-insights',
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
   * List open route regressions or retained incident history.
   * The default view returns recent open findings from enabled production monitors.
   * Use history to read saved investigations from the same workspace scope, including
   * rollback verification. The history ranks unresolved outcomes by the lower estimate
   * of excess breaches and then shows past outcomes in reverse update order.
   *
   * @returns WorkspaceRouteRegressionsResponse A page of up to 25 monitor findings.
   * @throws ApiError
   */
  public static listWorkspaceRouteRegressions({
    org,
    project,
    view = 'open',
    app,
    route,
    release,
    affectedRelease,
    outcome,
    offset,
  }: {
    /**
     * Workspace slug. X-Active-Org takes precedence when present.
     */
    org?: string,
    /**
     * Limit to the project slug or _standalone for apps outside projects.
     */
    project?: string,
    /**
     * open lists regressions still open; history lists closed ones.
     */
    view?: 'open' | 'history',
    /**
     * Case-insensitive app slug substring in history.
     */
    app?: string,
    /**
     * Case-insensitive substring of the method and route in history.
     */
    route?: string,
    /**
     * Release UUID or prefix in history, including baseline and rollback releases.
     */
    release?: string,
    /**
     * Exact UUID of the affected release in history.
     */
    affectedRelease?: string,
    /**
     * Limit history to one saved outcome.
     */
    outcome?: 'open' | 'waiting' | 'still_regressed' | 'recovered' | 'inconclusive' | 'superseded',
    /**
     * Number of matching history findings to skip.
     */
    offset?: number,
  }): CancelablePromise<WorkspaceRouteRegressionsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/analytics/route-regressions',
      query: {
        'org': org,
        'project': project,
        'view': view,
        'app': app,
        'route': route,
        'release': release,
        'affected_release': affectedRelease,
        'outcome': outcome,
        'offset': offset,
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
   * Per-route breakdown for opt-in apps.
   * Returns the `routes` array of the per-app metrics surface.
   * Without a selector, reads the app-wide fleet Prometheus aggregate
   * and merges retained discoveries. Single-box development may use
   * the gateway loopback snapshot. Explicit selectors read deployment-
   * attributed history for the selected scope. Labels use declared
   * templates when available. Common numeric, UUID and long hex
   * segments otherwise become `{id}`.
   *
   * @returns AppRoutesResponse The per-route rows for the app.
   * @throws ApiError
   */
  public static getAppRoutes({
    slug,
    environment,
    scope,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Registered named environment. Production follows the serving production lane, including the legacy default lane when it still serves. Mutually exclusive with scope.
     */
    environment?: string,
    /**
     * Explicit default scope. Omitting both selectors retains legacy aggregation.
     */
    scope?: 'default',
  }): CancelablePromise<AppRoutesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/routes',
      path: {
        'slug': slug,
      },
      query: {
        'environment': environment,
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
   * Read settled traffic for one HTTP method and route.
   * Environment selectors use deployment-attributed telemetry. Omitting both selectors reads all environments. Requests count in the UTC minute they were admitted. The effective window contains only complete, settled minutes inside the requested bounds. Metrics are omitted when admission or delivery coverage is unconfirmed or incomplete. Windows allow time for requests to finish and their telemetry to arrive. Without an explicit end, a lookback is measured from the latest settled minute.
   * @returns RouteTraffic Traffic and coverage for the effective window.
   * @throws ApiError
   */
  public static getAppRouteTraffic({
    slug,
    method,
    path,
    since,
    until,
    environment,
    scope,
    compare,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * HTTP method of the route whose request traffic is being read.
     */
    method: string,
    /**
     * Exact gateway route label without its method prefix.
     */
    path: string,
    /**
     * Lookback duration (default 24h) or RFC3339 timestamp.
     */
    since?: string,
    /**
     * Exclusive upper bound. Recent traffic is bounded by telemetry settlement.
     */
    until?: string,
    /**
     * Registered environment slug. Mutually exclusive with scope.
     */
    environment?: string,
    /**
     * Select the default lane. Mutually exclusive with environment.
     */
    scope?: 'default',
    /**
     * Include the immediately preceding window of the same effective duration for this route and scope.
     */
    compare?: 'previous',
  }): CancelablePromise<RouteTraffic> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/routes/traffic',
      path: {
        'slug': slug,
      },
      query: {
        'method': method,
        'path': path,
        'since': since,
        'until': until,
        'environment': environment,
        'scope': scope,
        'compare': compare,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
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
   * List scoped release markers and compare exact route traffic by deployment.
   * Requires environment or scope=default. With two deployment IDs, reads the same settled window for both releases in that environment. The effective window contains only complete, settled UTC minutes inside the requested bounds. Error rate and p95 are omitted when their sample is too small.
   * @returns RouteReleaseTraffic Release markers and any requested deployment comparison.
   * @throws ApiError
   */
  public static getAppRouteReleases({
    slug,
    method,
    path,
    since,
    until,
    environment,
    scope,
    baseline,
    candidate,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * HTTP method of the gateway route selected for release history.
     */
    method: string,
    /**
     * Gateway path label selected for the release comparison.
     */
    path: string,
    /**
     * Start of the release traffic window as a lookback duration or an RFC3339 timestamp. Defaults to 24h.
     */
    since?: string,
    /**
     * Exclusive end of the release traffic window. Comparisons without an explicit end use the latest whole minute settled for release evidence.
     */
    until?: string,
    /**
     * Registered environment slug for the release history and any comparison. Mutually exclusive with scope.
     */
    environment?: string,
    /**
     * Use the default release lane for comparison or marker history. Mutually exclusive with environment.
     */
    scope?: 'default',
    /**
     * Baseline deployment UUID. Requires candidate.
     */
    baseline?: string,
    /**
     * Candidate deployment UUID. Requires baseline.
     */
    candidate?: string,
  }): CancelablePromise<RouteReleaseTraffic> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/routes/releases',
      path: {
        'slug': slug,
      },
      query: {
        'method': method,
        'path': path,
        'since': since,
        'until': until,
        'environment': environment,
        'scope': scope,
        'baseline': baseline,
        'candidate': candidate,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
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
   * Save the exact verdict for a candidate release.
   * Save a settled comparison using its evidence digest and exact time bounds. Repeated saves return the original record. Changed or expired evidence returns a conflict.
   * @returns RouteReleaseVerdictSnapshot The saved verdict.
   * @throws ApiError
   */
  public static saveAppRouteReleaseVerdict({
    slug,
    method,
    path,
    since,
    until,
    baseline,
    candidate,
    requestBody,
    environment,
    scope,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * HTTP method from the comparison whose verdict is being saved.
     */
    method: string,
    /**
     * Exact gateway path from the comparison being saved, with its method supplied separately.
     */
    path: string,
    /**
     * Inclusive RFC3339 lower bound returned by the comparison.
     */
    since: string,
    /**
     * Exclusive RFC3339 upper bound returned by the comparison.
     */
    until: string,
    /**
     * Baseline deployment UUID.
     */
    baseline: string,
    /**
     * Candidate deployment UUID.
     */
    candidate: string,
    requestBody: SaveRouteReleaseVerdictRequest,
    /**
     * Registered environment slug bound to the saved comparison. Mutually exclusive with scope.
     */
    environment?: string,
    /**
     * Use the default lane for the verdict being saved. Mutually exclusive with environment.
     */
    scope?: 'default',
  }): CancelablePromise<RouteReleaseVerdictSnapshot> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/routes/verdicts',
      path: {
        'slug': slug,
      },
      query: {
        'method': method,
        'path': path,
        'since': since,
        'until': until,
        'environment': environment,
        'scope': scope,
        'baseline': baseline,
        'candidate': candidate,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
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
   * Review budgeted routes for one candidate release.
   * Select an environment or scope=default. The review uses a shared settled window and one budget revision. The default baseline is the single release that shared settled whole minutes with the candidate. Reviews with a selected pair and budgeted routes return an evidence digest when their window has settled.
   * @returns RouteReleaseReview Scoped release options and advisory verdicts, with regressions first.
   * @throws ApiError
   */
  public static getAppRouteReleaseReview({
    slug,
    id,
    baseline,
    environment,
    scope,
    since,
    until,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the candidate deployment whose budgeted routes are evaluated.
     */
    id: string,
    /**
     * Override the baseline deployment UUID.
     */
    baseline?: string,
    /**
     * Registered environment slug for the budgeted route review. Mutually exclusive with scope.
     */
    environment?: string,
    /**
     * Read budgets and release evidence from the default lane. Mutually exclusive with environment.
     */
    scope?: 'default',
    /**
     * Lookback duration for the budgeted review, or an RFC3339 start time. Defaults to 24h.
     */
    since?: string,
    /**
     * Exclusive upper bound. Defaults to the rollout completion time when available.
     */
    until?: string,
  }): CancelablePromise<RouteReleaseReview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployments/{id}/route-review',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'baseline': baseline,
        'environment': environment,
        'scope': scope,
        'since': since,
        'until': until,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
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
        500: `code: capacity — server-side error; retry with backoff.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Save the exact budgeted route review for a candidate release.
   * Save a settled review using the digest, release pair and time bounds reported by the review endpoint. Repeated saves return the original record. Changed or expired evidence returns a conflict.
   * @returns RouteReleaseReviewSnapshot The immutable saved budgeted route review.
   * @throws ApiError
   */
  public static saveAppRouteReleaseReview({
    slug,
    id,
    baseline,
    since,
    until,
    requestBody,
    environment,
    scope,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the candidate deployment that receives the saved review.
     */
    id: string,
    /**
     * UUID of the baseline deployment used by the reviewed results.
     */
    baseline: string,
    /**
     * Exact inclusive RFC3339 start returned with the reviewed evidence.
     */
    since: string,
    /**
     * Exact exclusive RFC3339 end returned with the reviewed evidence.
     */
    until: string,
    requestBody: SaveRouteReleaseReviewRequest,
    /**
     * Registered environment slug bound to the review evidence. Mutually exclusive with scope.
     */
    environment?: string,
    /**
     * Save the reviewed evidence from the default lane. Mutually exclusive with environment.
     */
    scope?: 'default',
  }): CancelablePromise<RouteReleaseReviewSnapshot> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployments/{id}/route-review',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'baseline': baseline,
        'environment': environment,
        'scope': scope,
        'since': since,
        'until': until,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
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
   * Prepare a closed canary window for a route review.
   * Select an environment or scope=default. Gregale uses retained requests attributed to the candidate and one baseline in whole shared minutes of the closed rollout. The bounds and baseline are returned when a unique comparison is ready. The review evaluates evidence sufficiency for each budgeted route.
   * @returns RouteReleaseReviewWindow The comparison window or its readiness status.
   * @throws ApiError
   */
  public static getAppRouteReleaseReviewWindow({
    slug,
    id,
    environment,
    scope,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Canonical candidate deployment UUID.
     */
    id: string,
    /**
     * Registered environment whose canary traffic is inspected. Supply either environment or scope.
     */
    environment?: string,
    /**
     * Explicit default lane. Mutually exclusive with environment.
     */
    scope?: 'default',
  }): CancelablePromise<RouteReleaseReviewWindow> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployments/{id}/route-review-window',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'environment': environment,
        'scope': scope,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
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
   * List saved budgeted route reviews for a candidate release.
   * Select an environment or scope=default to read the candidate's saved reviews for that scope. To read one review from its original environment, including after deletion, use environment_id and evidence_sha256.
   * @returns RouteReleaseReviewSnapshotPage Up to 10 saved route reviews ordered newest first, or at most one review with no continuation when filtering by digest.
   * @throws ApiError
   */
  public static listAppRouteReleaseReviews({
    slug,
    id,
    environment,
    scope,
    before,
    evidenceSha256,
    environmentId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the candidate deployment whose review history is being read.
     */
    id: string,
    /**
     * Registered environment slug used to filter saved route reviews. Mutually exclusive with scope.
     */
    environment?: string,
    /**
     * Read the default lane's saved route review history. Mutually exclusive with environment.
     */
    scope?: 'default',
    /**
     * Cursor returned with the preceding page of saved route reviews.
     */
    before?: string,
    /**
     * Exact evidence digest to look up within the selected release and scope. Mutually exclusive with before.
     */
    evidenceSha256?: string,
    /**
     * UUID of the original environment for an exact digest lookup. Requires evidence_sha256 and replaces environment and scope.
     */
    environmentId?: string,
  }): CancelablePromise<RouteReleaseReviewSnapshotPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployments/{id}/route-reviews',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'environment': environment,
        'scope': scope,
        'before': before,
        'evidence_sha256': evidenceSha256,
        'environment_id': environmentId,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * List saved route verdicts for the candidate release.
   * @returns RouteReleaseVerdictSnapshotPage Up to 20 saved verdicts ordered newest first.
   * @throws ApiError
   */
  public static listAppRouteReleaseVerdicts({
    slug,
    id,
    before,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the candidate deployment associated with the stored verdicts.
     */
    id: string,
    /**
     * Cursor returned by the preceding page.
     */
    before?: string,
  }): CancelablePromise<RouteReleaseVerdictSnapshotPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployments/{id}/route-verdicts',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'before': before,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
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
   * Persisted, bounded API route inventory
   * Returns up to 500 distinct observed method/template candidates with
   * first/last seen times and replay-safe request counts. Discovery has
   * its own operator opt-in, independent of exact request audit and its
   * 30-day retention. Undeclared paths can retain literal segments, so
   * operators must review path privacy before enabling discovery.
   *
   * @returns DiscoveredRoutesResponse Persisted discovered route candidates.
   * @throws ApiError
   */
  public static getAppDiscoveredRoutes({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<DiscoveredRoutesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/discovered-routes',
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
   * Add source maps of the scripts a deployment serves to web pages.
   * Browser errors then show the original file and line. A map replaces the one of the same path, and source text is not kept. A deployment keeps up to 1000 maps. The app keeps the maps of 20 deployments and 64 MiB compressed; the oldest deployments without traffic make room.
   * @returns ListIssueBrowserSourceMapsResponse All browser source maps of the deployment after the upload.
   * @throws ApiError
   */
  public static publishIssueBrowserSourceMaps({
    slug,
    deploymentId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the deployment that serves the scripts.
     */
    deploymentId: string,
    requestBody: PublishIssueBrowserSourceMapsRequest,
  }): CancelablePromise<ListIssueBrowserSourceMapsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/deployments/{deployment_id}/issue-browser-source-maps',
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
   * List a deployment's browser source maps.
   * @returns ListIssueBrowserSourceMapsResponse The deployment's browser source maps by script path.
   * @throws ApiError
   */
  public static listIssueBrowserSourceMaps({
    slug,
    deploymentId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the deployment that serves the scripts.
     */
    deploymentId: string,
  }): CancelablePromise<ListIssueBrowserSourceMapsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployments/{deployment_id}/issue-browser-source-maps',
      path: {
        'slug': slug,
        'deployment_id': deploymentId,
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
   * Delete a deployment's browser source maps.
   * Errors already reported keep their original file and line.
   * @returns void
   * @throws ApiError
   */
  public static deleteIssueBrowserSourceMaps({
    slug,
    deploymentId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the deployment that serves the scripts.
     */
    deploymentId: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/deployments/{deployment_id}/issue-browser-source-maps',
      path: {
        'slug': slug,
        'deployment_id': deploymentId,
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
   * Create or recover a GitHub ticket through the owned app connection.
   * Requires Issues entitlement, deploy-write and session MFA. Pins the owned installation and bound repository identity. Retains a server receipt before dispatch; reusing request_id with different inputs or binding is refused. An unconfirmed dispatch can only recover a marker-verified existing ticket after the 15-second dispatch window. A created result means the ticket exists and attachment must be retried with identical inputs. At most 100 receipts are retained per original issue. Installation Issues write permission is required; credentials remain server-side.
   * @returns NativeIssueTicketResult Durable ticket evidence and attachment state; created requires retrying attachment.
   * @throws ApiError
   */
  public static createNativeIssueTicket({
    slug,
    issueId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Original Gregale issue identity retained across creation retries.
     */
    issueId: string,
    /**
     * Explicit content, target repository and stable request identity for creation or recovery.
     */
    requestBody: CreateNativeIssueTicketRequest,
  }): CancelablePromise<NativeIssueTicketResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/issues/{issue_id}/native-tickets',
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
        409: `Request conflict or unconfirmed dispatch or retained receipt quota reached; preserve request inputs and recover the existing ticket.`,
        502: `GitHub rejected creation or connected credentials are unavailable.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Preview a linked Linear lifecycle using the stored owner connection.
   * Requires app read access and the app owner with Issues entitlement and deploy eligibility. Verifies the stored workspace/viewer/team and linked ticket identity. Returns status plus connection revision and group fingerprint for an explicit push. Archived and canceled or unfamiliar provider states require manual triage. No credentials are returned.
   * @returns NativeLinearIssueTrackerStatus Verified linked Linear status and current preview scope.
   * @throws ApiError
   */
  public static getNativeLinearIssueTrackerStatus({
    slug,
    issueId,
    linkId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Gregale issue identity whose current group contains the Linear reference.
     */
    issueId: string,
    /**
     * Stored Linear reference selected for explicit lifecycle synchronization.
     */
    linkId: string,
  }): CancelablePromise<NativeLinearIssueTrackerStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}/native-linear-status',
      path: {
        'slug': slug,
        'issue_id': issueId,
        'link_id': linkId,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `Connection or group changed or provider state requires manual triage.`,
        502: `Provider identity or credential availability could not be confirmed.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Explicitly push the Gregale lifecycle to its linked Linear ticket.
   * Requires the app owner with Issues entitlement and deploy-write and session MFA. desired_state must match the current open/resolved Gregale lifecycle. Sends a known provider snapshot and preview connection revision/group fingerprint. A changing lifecycle additionally requires an explicit active same-team workflow state UUID of the matching type. Rechecks scope before dispatch and after the provider response. Aligned lifecycles remain unchanged. A provider write already dispatched cannot be recalled and the two systems do not share an atomic transaction.
   * @returns NativeLinearIssueTrackerStatus Confirmed provider lifecycle and unchanged preview scope.
   * @throws ApiError
   */
  public static updateNativeLinearIssueTrackerStatus({
    slug,
    issueId,
    linkId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Gregale issue identity whose current group contains the Linear reference.
     */
    issueId: string,
    /**
     * Stored Linear reference selected for explicit lifecycle synchronization.
     */
    linkId: string,
    /**
     * Explicit lifecycle push with observed provider and connection/group scope.
     */
    requestBody: UpdateNativeLinearIssueTrackerStatusRequest,
  }): CancelablePromise<NativeLinearIssueTrackerStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}/native-linear-status',
      path: {
        'slug': slug,
        'issue_id': issueId,
        'link_id': linkId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `Provider snapshot or connection or group changed or the lifecycle is unsupported.`,
        502: `Provider operation or workflow selection could not be confirmed.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Create or recover a Linear ticket using the owner's stored team connection.
   * Requires the app owner with Issues entitlement and deploy-write and session MFA. Verifies the stored workspace/viewer/team before dispatch. request_id must be UUID v4 and is used as the provider issue ID. A durable receipt fences concurrent dispatch and preserves uncertain outcomes. Retry identical inputs to finish attachment; after an uncertain create use recover=true to query the stable UUID without needing a URL. Same-identity credential replacement preserves recovery. Changed identity or inputs conflict. Responses never include credentials. A provider write already dispatched cannot be recalled by disconnect.
   * @returns NativeIssueTicketResult Durable creation evidence; created means attachment requires retry and linked means the reference is confirmed.
   * @throws ApiError
   */
  public static createNativeLinearIssueTicket({
    slug,
    issueId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Original Gregale issue identity whose current group receives the confirmed Linear reference.
     */
    issueId: string,
    /**
     * Explicit ticket inputs and stable UUID; recovery is an explicit decision after an unconfirmed dispatch.
     */
    requestBody: CreateNativeLinearIssueTicketRequest,
  }): CancelablePromise<NativeIssueTicketResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/issues/{issue_id}/native-linear-tickets',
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
        409: `Connection or inputs changed or outcome is unconfirmed or request quota is exhausted.`,
        502: `Provider verification or credential availability failed or creation was explicitly rejected.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Read the app owner's Linear connection metadata.
   * Requires app read access and the app owner. Returns only non-secret identity and revision. Unconfigured apps return disconnected with revision zero. Inspection remains available after an Issues plan downgrade.
   * @returns IssueTrackerLinearConnection Linear connection metadata without credentials.
   * @throws ApiError
   */
  public static getIssueTrackerLinearConnection({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<IssueTrackerLinearConnection> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/issue-tracker-linear-connection',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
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
   * Connect or disconnect an owner-scoped Linear personal API key.
   * Requires the app owner with deploy-write and session MFA. Connecting additionally requires Issues entitlement and an account eligible to deploy. Verifies workspace and viewer and active team before sealing credentials. expected_revision fences competing changes. Disconnect erases credentials without provider access and remains available after a plan downgrade. This does not enable automatic sync or perform provider writes.
   * @returns IssueTrackerLinearConnection Updated non-secret connection metadata and revision.
   * @throws ApiError
   */
  public static updateIssueTrackerLinearConnection({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Explicit connection decision and known revision; personal API key is accepted only when connecting.
     */
    requestBody: UpdateIssueTrackerLinearConnectionRequest,
  }): CancelablePromise<IssueTrackerLinearConnection> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/issue-tracker-linear-connection',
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
        409: `The connection revision changed; read metadata again.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Read an automatic native tracker lifecycle policy.
   * Requires app read access and Issues entitlement. Unconfigured references return disabled with revision zero. Conflicts and blocked outcomes pause the worker until an owner explicitly re-enables an aligned policy.
   * @returns IssueTrackerAutoSync Opt-in policy and latest durable reconciliation outcome.
   * @throws ApiError
   */
  public static getIssueTrackerAutoSync({
    slug,
    issueId,
    linkId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Gregale issue identity whose current group contains the automatic sync reference.
     */
    issueId: string,
    /**
     * Stored GitHub or Linear reference whose automatic sync policy is inspected or configured.
     */
    linkId: string,
  }): CancelablePromise<IssueTrackerAutoSync> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}/auto-sync',
      path: {
        'slug': slug,
        'issue_id': issueId,
        'link_id': linkId,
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
   * Enable or disable future Gregale-to-tracker lifecycle pushes.
   * Requires the app owner, Issues entitlement, deploy-write and session MFA. expected_revision fences competing policy changes. Enabling requires either expected_status for GitHub or expected_linear_status plus distinct linear_open_state_id and linear_resolved_state_id for Linear, and expected_issue_state; the lifecycles must already match. Verifies active Linear workflows in the connected team. Pins the canonical group and owned repository binding or Linear connection revision. The background worker preserves uncertain pending writes and pauses on provider edits or unsupported states or changed groups/connections. Disabling does not require live provider access. Linear pending writes with an unconfirmed outcome are observed without redispatch; explicitly align and re-enable to resume. A provider write already dispatched during disable cannot be recalled.
   * @returns IssueTrackerAutoSync Persisted automatic sync policy with its new configuration revision.
   * @throws ApiError
   */
  public static updateIssueTrackerAutoSync({
    slug,
    issueId,
    linkId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Gregale issue identity whose current group contains the automatic sync reference.
     */
    issueId: string,
    /**
     * Stored GitHub or Linear reference whose automatic sync policy is inspected or configured.
     */
    linkId: string,
    /**
     * Explicit delegation decision and observed policy/native snapshot for automatic sync.
     */
    requestBody: UpdateIssueTrackerAutoSyncRequest,
  }): CancelablePromise<IssueTrackerAutoSync> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}/auto-sync',
      path: {
        'slug': slug,
        'issue_id': issueId,
        'link_id': linkId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `Policy or native snapshot changed or lifecycle alignment is required before delegation.`,
        502: `Native provider snapshot could not be confirmed.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Read a linked GitHub issue through the app owner's native installation.
   * Requires Issues entitlement and app read access. Verifies the caller-owned installation, pinned bound repository identity, current repository visibility and issue-group reference membership. GitHub installation credentials stay server-side. Linear native connections are unsupported.
   * @returns NativeIssueTrackerStatus Canonical issue, reference, connection and observed provider status.
   * @throws ApiError
   */
  public static getNativeIssueTrackerStatus({
    slug,
    issueId,
    linkId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Gregale issue identity whose canonical group owns the tracker reference.
     */
    issueId: string,
    /**
     * Tracker reference identity to read or synchronize through the native connection.
     */
    linkId: string,
  }): CancelablePromise<NativeIssueTrackerStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}/native-status',
      path: {
        'slug': slug,
        'issue_id': issueId,
        'link_id': linkId,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `Native connection missing, unsupported status or changed binding/reference.`,
        502: `Provider status could not be confirmed.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Push the current Gregale lifecycle through the native GitHub connection.
   * Requires deploy-write and session MFA. desired_state must match the current canonical Gregale issue. expected must be the observed linked GitHub status. Rechecks reference membership, installation ownership, repository identity and visibility before using server credentials. Refuses changed snapshots and unsupported states. Separate APIs cannot provide an atomic cross-provider transaction; preview again after uncertain outcomes.
   * @returns NativeIssueTrackerStatus Verified native connection and resulting provider status.
   * @throws ApiError
   */
  public static updateNativeIssueTrackerStatus({
    slug,
    issueId,
    linkId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Gregale issue identity whose canonical group owns the tracker reference.
     */
    issueId: string,
    /**
     * Tracker reference identity to read or synchronize through the native connection.
     */
    linkId: string,
    requestBody: UpdateNativeIssueTrackerStatusRequest,
  }): CancelablePromise<NativeIssueTrackerStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}/native-status',
      path: {
        'slug': slug,
        'issue_id': issueId,
        'link_id': linkId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `Native connection missing, unsupported status or changed snapshot.`,
        502: `Provider update could not be confirmed; preview again.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * List GitHub and Linear references across this canonical issue group.
   * Links remain attached to original issue identities through merges and splits. Returns at most 50 references per page; cursors are bound to the app and canonical issue.
   * @returns ListIssueTrackerLinksResponse References and an optional continuation cursor.
   * @throws ApiError
   */
  public static listIssueTrackerLinks({
    slug,
    issueId,
    cursor,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Issue group UUID that owns the external tracker references.
     */
    issueId: string,
    /**
     * Opaque continuation token from the preceding tracker-reference page.
     */
    cursor?: string,
  }): CancelablePromise<ListIssueTrackerLinksResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/issues/{issue_id}/tracker-links',
      path: {
        'slug': slug,
        'issue_id': issueId,
      },
      query: {
        'cursor': cursor,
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
   * Attach an existing tracker issue or update its display title.
   * Requires deploy-write and session MFA. Canonicalizes public GitHub issue and Linear URLs; ignores tracking queries, fragments and Linear title slugs. An existing group reference is reused. New references are capped at 20 per canonical group; existing references survive merges above that limit. Records actor activity. No provider request, ticket creation, access verification or status synchronization occurs.
   * @returns IssueTrackerLink Canonical reference and creation/update metadata.
   * @throws ApiError
   */
  public static putIssueTrackerLink({
    slug,
    issueId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Issue group UUID that owns the external tracker references.
     */
    issueId: string,
    requestBody: PutIssueTrackerLinkRequest,
  }): CancelablePromise<IssueTrackerLink> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/issues/{issue_id}/tracker-links',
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
        409: `Tracker-reference quota reached.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Remove a tracker reference from this issue group.
   * Requires deploy-write and session MFA. Records unlink activity; the provider ticket is unchanged.
   * @returns void
   * @throws ApiError
   */
  public static deleteIssueTrackerLink({
    slug,
    issueId,
    linkId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Issue group UUID whose selected tracker reference will be removed.
     */
    issueId: string,
    /**
     * Stored tracker-reference UUID to detach from the selected issue group.
     */
    linkId: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}',
      path: {
        'slug': slug,
        'issue_id': issueId,
        'link_id': linkId,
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
   * List the app's active browser keys.
   * The keys are public, so the list shows them in full.
   * @returns ListIssueBrowserKeysResponse The app's active browser keys, newest first.
   * @throws ApiError
   */
  public static listIssueBrowserKeys({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ListIssueBrowserKeysResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/issue-browser-keys',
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
   * Create a public key that web pages report errors with.
   * The key only reports errors, and only from its allowed origins. It does not expire. An app has at most 10 active browser keys.
   * @returns IssueBrowserKey The new browser key.
   * @throws ApiError
   */
  public static createIssueBrowserKey({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateIssueBrowserKeyRequest,
  }): CancelablePromise<IssueBrowserKey> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/issue-browser-keys',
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
   * Revoke a browser key at once.
   * @returns void
   * @throws ApiError
   */
  public static revokeIssueBrowserKey({
    slug,
    keyId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the browser key to revoke.
     */
    keyId: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/issue-browser-keys/{key_id}',
      path: {
        'slug': slug,
        'key_id': keyId,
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
   * CORS preflight for browser errors.
   * Allows POST with Authorization and Content-Type from any origin; the POST then refuses pages outside the key's allowed origins.
   * @returns void
   * @throws ApiError
   */
  public static preflightIssueBrowserEvents(): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'OPTIONS',
      url: '/v1/issue-events/browser',
    });
  }
  /**
   * Report a web page's errors with a browser key.
   * 1 to 10 errors in at most 64 KiB, from one of the key's allowed origins. Query strings and fragments are removed from every address, and only the browser's name and major version are kept from User-Agent. Browser errors open their own issues, never count as verified customer impact, and use at most half of each Issues limit. An event that names no deployment is filed under the environment's live one. Sending an event ID again records it once.
   * @returns IssueBrowserEventsResponse How many events were kept and dropped.
   * @throws ApiError
   */
  public static postIssueBrowserEvents({
    requestBody,
  }: {
    requestBody: IngestIssueBrowserEventsRequest,
  }): CancelablePromise<IssueBrowserEventsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/issue-events/browser',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
   * Read the automatic CPU-check policy.
   * Returns an owned app's deployment-check configuration with app-read access. Before the first save the policy is disabled at revision zero. Metadata remains readable without profiling entitlement or backend access.
   * @returns ProfileDeploymentPolicy Automatic check configuration and revision, including initial disabled defaults.
   * @throws ApiError
   */
  public static getProfileDeploymentPolicy({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ProfileDeploymentPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/profiles/deployment-policy',
      path: {
        'slug': slug,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Configure CPU checks for future successful rollouts.
   * Requires deploy-write access and the current policy revision; use zero for the initial save. Enabling requires a profiling plan and configured backend. Saving advances the revision and cancels pending checks; new completions use the new policy. The worker compares the previous successful deployment in the same environment and uses the selected runtime on both sides. Equal windows end at candidate creation for the baseline and start after rollout completion plus warm-up for the candidate. Retries preserve these windows, allow up to five attempts for late or insufficient data and remain inconclusive when data is absent. Deployment activation is independent of this background check.
   * @returns ProfileDeploymentPolicy Saved deployment CPU-check policy with a new revision.
   * @throws ApiError
   */
  public static saveProfileDeploymentPolicy({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Complete automatic profiling policy with revision protection.
     */
    requestBody: SaveProfileDeploymentPolicyRequest,
  }): CancelablePromise<ProfileDeploymentPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/profiles/deployment-policy',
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Inspect periodic route checks and their recent incident history.
   * App-read access and completed MFA are required. Returns up to 50 newest monitors with up to ten terminal observations each, including pinned baselines, confirmation transitions and comparison links. Samples remain in backend retention. Checks are advisory and never change rollout decisions.
   * @returns ListProfilePeriodicMonitorsResponse Bounded periodic monitor history.
   * @throws ApiError
   */
  public static listProfilePeriodicMonitors({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ListProfilePeriodicMonitorsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/profiles/periodic-monitors',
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
   * List recent automatic CPU-check receipts.
   * Returns up to fifty receipts for the owned app with app-read access, newest first. Receipts keep the snapshotted policy, exact windows, attempt state and authenticated comparison link. Metadata is retained for thirty days; saved investigations retain their existing lifetime and fifty-record quota. This read does not query CPU samples.
   * @returns ListProfileDeploymentChecksResponse Recent deployment profiling receipts with authenticated drill-down links.
   * @throws ApiError
   */
  public static listProfileDeploymentChecks({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ListProfileDeploymentChecksResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/profiles/deployment-checks',
      path: {
        'slug': slug,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Read the CPU-check receipt for a deployment.
   * Reads an owned app's receipt by deployment UUID with app-read access. Missing or foreign receipts return not found. A saved-investigation link restores the differential flamegraph; if the investigation quota was full or the saved record was deleted, the link keeps the original comparison selections instead. Missing baseline comparisons have no link.
   * @returns ProfileDeploymentCheck Single deployment CPU-check receipt and comparison selection.
   * @throws ApiError
   */
  public static getProfileDeploymentCheck({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Deployment UUID for an automatic profiling receipt.
     */
    id: string,
  }): CancelablePromise<ProfileDeploymentCheck> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/profiles/deployment-checks/{id}',
      path: {
        'slug': slug,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * List retained CPU assessments for a deployment's canary stages.
   * Requires app-read access and completed MFA. Returns bounded, newest-first stage assessments retained for 30 days, including exact fixed profile windows, policy revision, threshold evidence and retry state. Use next_cursor as before to read older stages. The read never queries profile samples.
   * @returns ProfileCanaryHistoryPage Newest-first canary stage history page.
   * @throws ApiError
   */
  public static listProfileCanaryChecks({
    slug,
    deployment,
    limit = 5,
    before,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Canary deployment UUID.
     */
    deployment: string,
    /**
     * Maximum number of canary stage assessments to return.
     */
    limit?: number,
    /**
     * Opaque cursor from the prior page's next_cursor.
     */
    before?: string,
  }): CancelablePromise<ProfileCanaryHistoryPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/profiles/canary-checks/{deployment}',
      path: {
        'slug': slug,
        'deployment': deployment,
      },
      query: {
        'limit': limit,
        'before': before,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * List saved profiling investigations.
   * Lists up to 50 investigations for an owned app, ordered by last update and UUID. Requires existing app-read access. Metadata remains readable after profile expiry, plan downgrades or backend outages; this operation does not query CPU samples.
   * @returns ListProfileInvestigationsResponse Bounded saved-investigation list with per-window eligibility.
   * @throws ApiError
   */
  public static listProfileInvestigations({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ListProfileInvestigationsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/profiles/investigations',
      path: {
        'slug': slug,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Save profiling comparison selections and notes.
   * Creates comparison metadata for retained deployments belonging to the owned app. Requires profiling entitlement and deploy-write access. Use expected_revision 0. Stores notes and selections without querying or retaining profile samples; sharing requires authenticated app access.
   * @returns ProfileInvestigationResponse Created metadata and authenticated dashboard link.
   * @throws ApiError
   */
  public static createProfileInvestigation({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * New investigation with expected_revision 0 and complete comparison selections.
     */
    requestBody: SaveProfileInvestigationRequest,
  }): CancelablePromise<ProfileInvestigationResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/profiles/investigations',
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
   * Read a saved investigation and window retention status.
   * Reads saved metadata by its app-owned UUID with baseline and candidate eligibility under the current plan. Requires app-read access. Returned links require authentication and app ownership. A retained status establishes query eligibility, not sample presence.
   * @returns ProfileInvestigationResponse Saved selections and notes with current retention eligibility.
   * @throws ApiError
   */
  public static getProfileInvestigation({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Saved investigation UUID belonging to this app.
     */
    id: string,
  }): CancelablePromise<ProfileInvestigationResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/profiles/investigations/{id}',
      path: {
        'slug': slug,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Update a saved profiling investigation using its current revision.
   * Replaces metadata using the current revision and deploy-write access. Unchanged expired selections permit commentary edits; changed selections recheck profiling entitlement, retention and deployment ownership. Concurrent edits return 409. Saving does not extend profile retention.
   * @returns ProfileInvestigationResponse Updated metadata with a new saved revision.
   * @throws ApiError
   */
  public static updateProfileInvestigation({
    slug,
    id,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Saved investigation UUID belonging to this app.
     */
    id: string,
    /**
     * Complete metadata replacement with the currently observed saved revision.
     */
    requestBody: SaveProfileInvestigationRequest,
  }): CancelablePromise<ProfileInvestigationResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/profiles/investigations/{id}',
      path: {
        'slug': slug,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Delete a saved profiling investigation.
   * Deletes metadata for an owned app using the current revision and deploy-write access. A stale revision returns 409, preserving concurrent edits. Deletion frees one saved-investigation slot and leaves backend profile retention unchanged.
   * @returns void
   * @throws ApiError
   */
  public static deleteProfileInvestigation({
    slug,
    id,
    expectedRevision,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Saved investigation UUID belonging to this app.
     */
    id: string,
    /**
     * Current saved revision to prevent deleting concurrent edits.
     */
    expectedRevision: number,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/profiles/investigations/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'expected_revision': expectedRevision,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Check a saved comparison for CPU regressions.
   * Checks the exact saved windows with deploy-write access. Both relative and absolute CPU-rate thresholds must be met for a total, comparable function or complete call path. Missing samples, insufficient capture coverage, recorded failures or unavailable history produce a stored inconclusive assessment. This heuristic does not establish deployment causality or statistical confidence. Returns a new revision; concurrent edits or checks return 409. Later edits make the preserved assessment stale when its investigation_revision differs from the saved revision. Existing profiling query limits and retention apply; raw profiles are never stored.
   * @returns ProfileInvestigationResponse Saved regression assessment with incremented revision and authenticated comparison link.
   * @throws ApiError
   */
  public static checkProfileRegression({
    slug,
    id,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * App-owned investigation UUID to assess.
     */
    id: string,
    /**
     * Current saved revision and optional complete threshold configuration; omit options for defaults.
     */
    requestBody: CheckProfileRegressionRequest,
  }): CancelablePromise<ProfileInvestigationResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/profiles/investigations/{id}/check',
      path: {
        'slug': slug,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Query sampled application CPU by deployment.
   * Internal opt-in profiling. Returns function CPU totals and call paths; missing samples are explicitly empty. Times must fall within the plan retention window.
   * @returns ProfileResponse Sampled CPU profile and source symbols.
   * @throws ApiError
   */
  public static getAppProfiles({
    slug,
    deploymentId,
    runtime,
    start,
    end,
    route,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Deployment belonging to the selected app.
     */
    deploymentId: string,
    /**
     * Runtime name attached by the compute broker.
     */
    runtime: string,
    /**
     * Inclusive capture start.
     */
    start: string,
    /**
     * Capture end after start.
     */
    end: string,
    /**
     * Static METHOD /pattern or [unattributed]; omitted selects all CPU.
     */
    route?: string,
  }): CancelablePromise<ProfileResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/profiles',
      path: {
        'slug': slug,
      },
      query: {
        'deployment_id': deploymentId,
        'runtime': runtime,
        'start': start,
        'end': end,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Compare deployment CPU profiles normalized by capture duration.
   * Reads authorized deployment windows from the private profiling backend. Each function delta uses self CPU seconds divided by selected window seconds. Traffic and allocation changes also affect the result.
   * @returns ProfileCompareResponse CPU rate deltas or an explicit unavailable comparison reason.
   * @throws ApiError
   */
  public static compareAppProfiles({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Baseline and candidate capture selections.
     */
    requestBody: ProfileCompareRequest,
  }): CancelablePromise<ProfileCompareResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/profiles/compare',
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
   * Query the continuous live heap near a window end.
   * Requires profiling.kinds to include heap. The query is narrowed to the last collection window before end so merged snapshots are not summed. Values are live heap bytes.
   * @returns ProfileHeapResponse Live heap functions and call paths.
   * @throws ApiError
   */
  public static getAppHeapProfile({
    slug,
    deploymentId,
    runtime,
    start,
    end,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Deployment whose live heap to read.
     */
    deploymentId: string,
    /**
     * Runtime the heap snapshots were collected under.
     */
    runtime: string,
    /**
     * Earliest acceptable snapshot time.
     */
    start: string,
    /**
     * Point in time to inspect.
     */
    end: string,
  }): CancelablePromise<ProfileHeapResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/profiles/heap',
      path: {
        'slug': slug,
      },
      query: {
        'deployment_id': deploymentId,
        'runtime': runtime,
        'start': start,
        'end': end,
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
   * List the app's on-demand profile captures, newest first.
   * @returns ProfileCaptureList Up to 50 captures retained for 7 days.
   * @throws ApiError
   */
  public static listProfileCaptures({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ProfileCaptureList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/profiles/captures',
      path: {
        'slug': slug,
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
   * Capture CPU and/or heap profiles from a running instance now.
   * Queues a bounded capture on the requested or earliest-started RUNNING instance; parked apps are not woken. Poll the capture until status is ready or failed. One capture per app runs at a time; an account can start 60 per hour. Gregale also queues a heap capture automatically (trigger memory_pressure) when an instance runs low on memory, at most once per hour per app.
   * @returns ProfileCapture Capture queued.
   * @throws ApiError
   */
  public static createProfileCapture({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody?: CreateProfileCaptureRequest,
  }): CancelablePromise<ProfileCapture> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/profiles/captures',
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Read one on-demand profile capture.
   * @returns ProfileCapture Capture status and collected profile summary.
   * @throws ApiError
   */
  public static getProfileCapture({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Profile capture id.
     */
    id: string,
  }): CancelablePromise<ProfileCapture> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/profiles/captures/{id}',
      path: {
        'slug': slug,
        'id': id,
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
   * Delete an on-demand profile capture.
   * Deletes the capture and its profiles with deploy-write access, freeing its share of the account's capture storage at once. A capture still queued or running is cancelled and its profiles are discarded.
   * @returns void
   * @throws ApiError
   */
  public static deleteProfileCapture({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Profile capture id.
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/profiles/captures/{id}',
      path: {
        'slug': slug,
        'id': id,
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
   * Merged functions and call paths of one capture kind.
   * @returns ProfileCaptureView CPU nanoseconds or live heap bytes merged across the instance's processes.
   * @throws ApiError
   */
  public static getProfileCaptureView({
    slug,
    id,
    kind,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Capture whose merged view to read.
     */
    id: string,
    /**
     * cpu, heap, stacks, block or mutex; defaults to the capture's first kind.
     */
    kind?: 'cpu' | 'heap' | 'stacks' | 'block' | 'mutex',
  }): CancelablePromise<ProfileCaptureView> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/profiles/captures/{id}/view',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'kind': kind,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Download one capture kind as a merged gzip pprof profile.
   * @returns binary gzip-compressed pprof protobuf for go tool pprof, speedscope or Pyroscope.
   * @throws ApiError
   */
  public static downloadProfileCapture({
    slug,
    id,
    kind,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Capture to download.
     */
    id: string,
    /**
     * Kind to download as pprof: cpu, heap, stacks, block or mutex; defaults to the capture's first kind.
     */
    kind?: 'cpu' | 'heap' | 'stacks' | 'block' | 'mutex',
  }): CancelablePromise<Blob> {
    return __request(this?.clientConfig ?? OpenAPI, {
      responseType: 'blob',
      method: 'GET',
      url: '/v1/apps/{slug}/profiles/captures/{id}/pprof',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'kind': kind,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Compare one capture kind with an earlier capture of the same app.
   * Merges both captures and returns every call path and function with its baseline value, candidate value and difference, largest growth first. Values are not rescaled; captures of different durations or deployments carry warnings.
   * @returns ProfileCaptureDiff Differential view in the kind's unit.
   * @throws ApiError
   */
  public static diffProfileCaptures({
    slug,
    id,
    base,
    kind,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Candidate capture id.
     */
    id: string,
    /**
     * Baseline capture id of the same app.
     */
    base: string,
    /**
     * cpu, heap, stacks, block or mutex; defaults to a kind both captures collected, preferring heap.
     */
    kind?: 'cpu' | 'heap' | 'stacks' | 'block' | 'mutex',
  }): CancelablePromise<ProfileCaptureDiff> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/profiles/captures/{id}/diff',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'base': base,
        'kind': kind,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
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
   * Read the production route removal policy.
   * Requires apps:read or admin and completed MFA. An unconfigured app reports revision 0 and mode report.
   * @returns RouteRemovalPolicy Current policy and durable production baseline.
   * @throws ApiError
   */
  public static getRouteRemovalPolicy({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<RouteRemovalPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-removal/policy',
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
   * Configure server route removal enforcement.
   * Requires account admin authorization and completed MFA. expected_revision is mandatory. First configuration requires one production baseline at 100 percent, or no production deployments. Policy changes invalidate previous approvals. Quiet observation begins when a policy first adopts a baseline, resets on full cutover or capture changes, and survives policy mode changes.
   * @returns RouteRemovalPolicy Saved route retirement policy.
   * @throws ApiError
   */
  public static setRouteRemovalPolicy({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SetRouteRemovalPolicyRequest,
  }): CancelablePromise<RouteRemovalPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/route-removal/policy',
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
        409: `code: conflict`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List production lifecycle review history
   * Requires read authorization and completed MFA. Returns newest retained reviews first by immutable review ID. Successful production traffic increases and blocked application review attempts are retained; rolled-back successful reviews and direct SQL rejections are not retained. Captures and graph IDs are historical metadata. Approval status is evaluated at read time and is not a fresh rollout authorization. Older reviews may have no recorded binding evidence. Metadata is bounded to 20 approvals, 64 captures and 64 graph IDs per approval; truncated indicates omitted metadata. Full successor pins remain available through the approval receipt endpoint. Configuration snapshots, credentials and OpenAPI payloads are never returned.
   * @returns RouteLifecycleHistoryPage Retained production lifecycle reviews
   * @throws ApiError
   */
  public static listRouteLifecycleHistory({
    slug,
    limit = 10,
    before,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Maximum retained reviews to return.
     */
    limit?: number,
    /**
     * Retained app-owned review ID from next_cursor.
     */
    before?: string,
  }): CancelablePromise<RouteLifecycleHistoryPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-lifecycle/history',
      path: {
        'slug': slug,
      },
      query: {
        'limit': limit,
        'before': before,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Approve exact captured lifecycle successor changes.
   * Requires account admin authorization, owner or organization owner/admin identity, completed MFA and same-origin session protection. The server validates explicit authorized canonical or verified custom-domain HTTPS successor mappings against captured inline rooted OpenAPI operation contracts. Unknown or incompatible results fail closed. Receipt bindings include gate, saved requirements and removal policy revisions, configured policy fingerprint and authoritative capture hashes. Receipts expire after one hour and bind destination ownership, capture, hostname and production routing. Destination capture, domain, rule and routing changes invalidate receipts. All destination pins must be supplied together; project destinations require one active production graph member and verified frozen workload settings; ambiguous routing is unavailable for approval. Only successor-review findings on production traffic increases may be cleared; other lifecycle, removal and contract checks remain enforced. Workers also require the receipt database configuration binding to remain current.
   * @returns RouteLifecycleApproval Durable compatibility approval receipt.
   * @throws ApiError
   */
  public static approveRouteLifecycle({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: ApproveRouteLifecycleRequest,
  }): CancelablePromise<RouteLifecycleApproval> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/route-lifecycle/approvals',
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
        409: `code: conflict`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Inspect an app-owned lifecycle approval receipt.
   * Requires read authorization and completed MFA. Returns the persisted review bindings and capture invalidation timestamp. An expired or policy-stale receipt remains readable and does not authorize a production traffic increase.
   * @returns RouteLifecycleApproval Persisted approval receipt.
   * @throws ApiError
   */
  public static getRouteLifecycleApproval({
    slug,
    approvalId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * App-owned lifecycle approval receipt identifier.
     */
    approvalId: string,
  }): CancelablePromise<RouteLifecycleApproval> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-lifecycle/approvals/{approval_id}',
      path: {
        'slug': slug,
        'approval_id': approvalId,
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
   * Store an authenticated approval for exact route removal.
   * Requires account admin authorization and completed MFA. Uses server-owned captures, canonical successor mappings and retained production telemetry. Requires a staged baseline exposing old and successor routes, compatible successors in the candidate, the configured quiet grace period and explicit observed-only acknowledgement. Approver and timestamps are derived from authentication and server time. Approval is recorded durably. Local attestations and uploaded readiness statuses cannot satisfy this authorization. An approval does not waive other deployment or contract gates.
   * @returns RouteRemovalApproval Durable approval receipt.
   * @throws ApiError
   */
  public static approveRouteRemoval({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: ApproveRouteRemovalRequest,
  }): CancelablePromise<RouteRemovalApproval> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/route-removal/approvals',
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
        409: `code: conflict`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read authoritative route removal blockers.
   * Requires apps:read or admin and completed MFA. Uses the same evaluator as production traffic transitions. This read is advisory; enforcement repeats within the traffic transaction. Missing captures, stale approvals, changed policies or renewed old-route observations block enforce mode.
   * @returns RouteRemovalCheck Current policy, removed operations and blockers.
   * @throws ApiError
   */
  public static checkRouteRemoval({
    slug,
    deploymentId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Candidate deployment whose removed routes are evaluated.
     */
    deploymentId: string,
  }): CancelablePromise<RouteRemovalCheck> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-removal/check',
      path: {
        'slug': slug,
      },
      query: {
        'deployment_id': deploymentId,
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
   * Read saved route requirements.
   * Read the current normalized version 2 route intent and its revision. Public exception rationale is replaced before storage. Requires apps:read or admin and completed MFA. This is the current record; previous revisions remain in customer version control.
   * @returns SavedRouteRequirements Current saved route intent.
   * @throws ApiError
   */
  public static getSavedRouteRequirements({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<SavedRouteRequirements> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-requirements',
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
   * Save route requirements with a revision check.
   * Save version 2 route groups or exact assignments after comparing expected_revision. Use 0 to create the first record. Identical normalized intent at the current revision is a no-op. Requires deploy:write or admin and completed MFA. Does not change gateway configuration or invoke application routes.
   * @returns SavedRouteRequirements Saved normalized route intent and current revision.
   * @throws ApiError
   */
  public static saveRouteRequirements({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SaveRouteRequirementsRequest,
  }): CancelablePromise<SavedRouteRequirements> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/route-requirements',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `Invalid revision or requirements document.`,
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
   * Check saved intent against a captured deployment.
   * Read saved requirements, current account/app policy and the selected app-owned capture in one consistent snapshot. Requires apps:read or admin and completed MFA. Violated and unknown findings return a report with 200; unavailable inventory never passes. The result checks current configured policy rather than historical gateway behavior or runtime authorization. No report is persisted and no application request is sent.
   * @returns RouteRequirementsCheck Current policy coverage with saved revision and capture provenance.
   * @throws ApiError
   */
  public static checkRouteRequirements({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CheckRouteRequirementsRequest,
  }): CancelablePromise<RouteRequirementsCheck> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/route-requirements/check',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `Invalid deployment identity or expected revision.`,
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
   * Read current production monitoring and recovery progress.
   * Requires app read access and completed MFA. Joins current default-scope production route evidence, metadata for the saved open incident, pending checked rollbacks across app scopes, and pending or failed restart handoffs. Reads do not wake workloads, change traffic, or declare incident recovery. Component availability and bounded-list truncation are explicit. Deployment smoke verification remains a separate launch-time result. Customer identities, request evidence, free-form rollback reasons and internal restart errors are omitted. An environment selector or scope=default returns an attributed scoped summary, scoped health and explicitly scoped recovery records; aggregate route-monitor evaluations and unscoped restart handoffs are omitted.
   * @returns AppOperationalSummary Independently observed operational facts; unavailable components remain explicit.
   * @throws ApiError
   */
  public static getAppOperationalSummary({
    slug,
    environment,
    scope,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Environment whose passive operational summary is requested; omit for the default scope.
     */
    environment?: string,
    /**
     * Choose default-scope operational evidence; do not combine with an environment selector.
     */
    scope?: 'default',
  }): CancelablePromise<AppOperationalSummary> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/operational-summary',
      path: {
        'slug': slug,
      },
      query: {
        'environment': environment,
        'scope': scope,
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
   * Read effective advisory budgets for one environment.
   * Requires app read access and completed MFA. Defaults to app-budget inheritance. Reports immutable identity, override revision and parent revision. Excludes customer grouping and recovery actions.
   * @returns EnvironmentRouteBudgets Effective advisory route budgets and their policy source.
   * @throws ApiError
   */
  public static getEnvironmentRouteBudgets({
    slug,
    scope,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Select scope=default or one registered environment, exactly one selector is required.
     */
    scope?: 'default',
    /**
     * Registered named environment; cannot be combined with scope.
     */
    environment?: string,
  }): CancelablePromise<EnvironmentRouteBudgets> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-budgets',
      path: {
        'slug': slug,
      },
      query: {
        'scope': scope,
        'environment': environment,
      },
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
   * Save a reviewed environment budget override or restore inheritance.
   * Requires deployment write access, completed MFA and account admission. Enabling requires telemetry entitlement. Pins app/environment identities and both revisions atomically. A save increments the override revision and resets completed observation windows, including return to inheritance. Request UUID and body are bound to a durable native receipt; replay returns the original result after later edits. No traffic, release gate, production monitor, incident or automatic rollback changes. Body limit is 16 KiB.
   * @returns EnvironmentRouteBudgets Saved intent or original replay receipt.
   * @throws ApiError
   */
  public static setEnvironmentRouteBudgets({
    slug,
    requestBody,
    scope,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SetEnvironmentRouteBudgetsRequest,
    /**
     * Select scope=default or one registered environment, exactly one selector is required.
     */
    scope?: 'default',
    /**
     * Registered named environment; cannot be combined with scope.
     */
    environment?: string,
  }): CancelablePromise<EnvironmentRouteBudgets> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/route-budgets',
      path: {
        'slug': slug,
      },
      query: {
        'scope': scope,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        402: `Enabling requires telemetry entitlement and account admission.`,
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
   * Read an original durable environment budget receipt.
   * Requires current app read access and completed MFA. Matches account, app and current immutable project/environment identities. Returns historical committed policy revisions and the exact original request fingerprint, excluding configuration values. Later policy edits do not replace this receipt. A missing, inaccessible or unavailable receipt never proves non-commit. This endpoint performs no mutation, replay, approval or expiry renewal and does not establish runtime health.
   * @returns EnvironmentRouteBudgetReceipt Historical policy-intent receipt, not current configuration or runtime completion.
   * @throws ApiError
   */
  public static getEnvironmentRouteBudgetReceipt({
    slug,
    requestId,
    scope,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Exact original nonzero request UUID.
     */
    requestId: string,
    /**
     * Select scope=default or one registered environment; exactly one selector is required.
     */
    scope?: 'default',
    /**
     * Current named environment containing the original receipt; mutually exclusive with scope=default.
     */
    environment?: string,
  }): CancelablePromise<EnvironmentRouteBudgetReceipt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-budgets/receipts/{request_id}',
      path: {
        'slug': slug,
        'request_id': requestId,
      },
      query: {
        'scope': scope,
        'environment': environment,
      },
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
   * Read advisory production route monitoring intent.
   * Defaults to disabled, revision zero and no routes. Requires app read access and completed MFA. Configuration is independent of the canary guard. customer_group_by optionally evaluates the same absolute budgets per request-time tenant or API consumer.
   * @returns RouteMonitorConfig Current advisory production monitor configuration.
   * @throws ApiError
   */
  public static getRouteMonitor({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<RouteMonitorConfig> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-monitor',
      path: {
        'slug': slug,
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
   * Save advisory production route budgets with a revision check.
   * Requires deployment write access and completed MFA. Enabling requires request telemetry entitlement and routes with absolute budgets. customer_group_by optionally evaluates the same budgets per request-time tenant or API consumer. Replacement intent requires expected_revision; identical intent is a no-op. Changed intent supersedes an open incident without claiming recovery and requires fresh windows. Disabled intent remains writable after a downgrade. Body limit is 16 KiB.
   * @returns RouteMonitorConfig Updated or unchanged production monitoring intent.
   * @throws ApiError
   */
  public static setRouteMonitor({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SetRouteMonitorRequest,
  }): CancelablePromise<RouteMonitorConfig> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/route-monitor',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        402: `Enabling production monitoring requires request telemetry entitlement.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `Monitor revision changed.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Suggest edge rules for observed routes with what-if estimates.
   * Read-only route advisor. Reads retained request telemetry for
   * the app's busiest observed routes across deployments and suggests three
   * kinds of edge rules: cache for anonymous, successful GET routes with
   * repeat traffic; async for POST routes that time out or exceed a 10 s
   * p95; and a per-consumer throttle when one consumer dominates a route and
   * a limit exists that no other observed consumer reaches. A route needs at
   * least 200 requests in the window, and routes that already have a rule of
   * the suggested kind (enabled or not) are skipped.
   *
   * Each suggestion carries its evidence, an estimate replayed from the same
   * window, cautions, and ready-to-create rule bodies: one per hostname (the
   * platform hostname and every verified custom domain), always disabled.
   * Nothing is applied; create the rules with POST /v1/apps/{slug}/edge-rules
   * and enable them after review. Suggestion IDs are stable for the same
   * kind, method and route. Estimates are observed_only and upper bounds:
   * the cache estimate cannot see credential headers or query strings.
   * Uses the normal read scopes, completed MFA and the DebugTelemetryEnabled
   * plan gate.
   *
   * @returns RouteAdviceResponse Route advisor suggestions for the window.
   * @throws ApiError
   */
  public static getRouteAdvice({
    slug,
    since = '168h',
    until,
    cacheMaxAge = 60,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Positive lookback duration (for example 7d) or RFC3339 start timestamp; clamped to current plan retention.
     */
    since?: string,
    /**
     * Exclusive end of the advice window, default now; must be within retained telemetry and not in the future.
     */
    until?: string,
    /**
     * What-if cache lifetime in seconds for cache estimates and proposed cache rules.
     */
    cacheMaxAge?: number,
  }): CancelablePromise<RouteAdviceResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/routes/advice',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
        'until': until,
        'cache_max_age': cacheMaxAge,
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
   * Show which routes keep a scale-to-zero app awake.
   * Read-only awake-time report. Awake time is the app's billed
   * running time (plan RAM + 8 MB per running second) from the usage
   * ledger. It is attributed, minute by minute, to the routes whose
   * requests restarted the idle timer: a 2xx response from an instance, or
   * a request that cold-booted it. Requests the gateway answered itself
   * (edge cache hits, edge answers, rejected credentials) never wake the
   * app and are not counted.
   *
   * For each of the busiest ten routes the report estimates the awake time
   * and the change in cold wakes had that route's requests never reached
   * the app, flags routes called at a steady interval (uptime monitors,
   * pollers), and suggests serving anonymous GET traffic from the edge
   * cache or calling less often than the idle timeout. Awake time no
   * request explains (synthetic probes, scheduled prewarm, minimum
   * instances, queue, cron and waitUntil work) is reported as
   * unattributed. Minute resolution makes every figure an estimate. Uses
   * the normal read scopes, completed MFA and the DebugTelemetryEnabled
   * plan gate.
   *
   * @returns RouteAwakeResponse Awake time and the routes that caused it.
   * @throws ApiError
   */
  public static getRouteAwake({
    slug,
    since = '168h',
    until,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Start of the awake report window: a positive lookback duration (for example 7d) or an RFC3339 timestamp, clamped to current plan retention.
     */
    since?: string,
    /**
     * Exclusive end of the window, default now; must be within retained telemetry and not in the future.
     */
    until?: string,
  }): CancelablePromise<RouteAwakeResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/routes/awake',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
        'until': until,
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
   * List the app's proactive route insights.
   * Findings the route insights evaluator records every six hours for
   * apps that ran in the last day: `kept_awake` when a client
   * calling a route at a steady interval keeps a mostly-awake app from
   * parking, `cacheable` when the gateways measured a route safe to
   * cache for a given lifetime, and, for routes that already have a cache
   * rule, `cache_stale` when refills found the body changed
   * before the rule's max-age ran out and `cache_too_short` when the body
   * stayed the same far longer. Active insights come first, then those
   * resolved in the last seven days. An insight resolves after a day
   * without being observed. Subscribe app webhooks to
   * `routes.insight.detected` and `routes.insight.resolved` to be told of
   * each transition; the webhook payload is the same insight object.
   * Uses the normal read scopes, completed MFA and the
   * DebugTelemetryEnabled plan gate.
   *
   * @returns RouteInsightsResponse The app's route insights.
   * @throws ApiError
   */
  public static getRouteInsights({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<RouteInsightsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/routes/insights',
      path: {
        'slug': slug,
      },
      errors: {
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
   * Apply a route insight's fix.
   * Applies the edge-rule change the insight's `fix` describes: `create_cache_rule` creates an enabled `@app`
   * cache rule with the measured safe max-age, `set_cache_max_age` and
   * `disable_cache_rule` change the cache rule serving exactly this route,
   * and `add_cache_override` adds a narrower rule ahead of a rule that also
   * covers other routes. A `cache_stale` fix then purges the route's cached
   * responses. Rules are written through the same path as the edge-rules
   * API, so plan quotas, validation and fleet convergence apply.
   *
   * `fix_id` must be the `fix.id` the insight lists now; if the insight or
   * the app's edge rules changed, the request fails with 409
   * `route_insight_fix_changed` and nothing is written. An insight that is
   * resolved or has no fix fails with 409 `route_insight_no_fix`. On
   * success the route's affected insights resolve with `fix_action` and
   * `fixed_at`, and stay resolved for at least one evidence window. Uses
   * the deploy-write scopes, completed MFA, the DebugTelemetryEnabled plan
   * gate and Idempotency-Key replay.
   *
   * @returns RouteInsightFixResponse The fix was applied.
   * @throws ApiError
   */
  public static fixRouteInsight({
    slug,
    id,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The insight id from GET /v1/apps/{slug}/routes/insights.
     */
    id: string,
    requestBody: RouteInsightFixRequest,
  }): CancelablePromise<RouteInsightFixResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/routes/insights/{id}/fix',
      path: {
        'slug': slug,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The insight has no fix to apply (\`route_insight_no_fix\`), or the fix changed since it was read (\`route_insight_fix_changed\`).`,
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
   * Read the routes served first and last when an app is saturated.
   * Route priorities order the queue requests wait in while every
   * routable instance of the app is busy. Critical requests are served
   * before normal ones and normal before bulk; within a class the queue
   * stays first in, first out, and the request already at the head is never
   * moved. When the queue is full, a request takes the place of the newest
   * waiting request of a lower class, which receives the usual 503 with
   * Retry-After. Saved rules apply when present (source configured);
   * otherwise the app's route-health selectors are critical (route_health);
   * otherwise there are none. Crawlers and link-preview bots that match no
   * rule are bulk. Requires app read access and completed MFA.
   *
   * @returns RoutePrioritiesResponse The app's effective route priorities.
   * @throws ApiError
   */
  public static getRoutePriorities({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<RoutePrioritiesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-priorities',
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
   * Replace an app's saved route priorities.
   * Saves at most 20 rules, matched in order; the first match wins. A path
   * is a route template (/users/{id}) or an edge-rule glob (/exports*); an
   * omitted method matches every method. An empty list saves "no
   * priorities" and turns off the route-health default. Gateways apply the
   * change within 30 seconds. Requires deploy write access and completed
   * MFA. Body limit is 16 KiB.
   *
   * @returns RoutePrioritiesResponse The effective route priorities after saving.
   * @throws ApiError
   */
  public static setRoutePriorities({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SetRoutePrioritiesRequest,
  }): CancelablePromise<RoutePrioritiesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/route-priorities',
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
   * Delete an app's saved route priorities.
   * Deletes saved rules so the route-health default applies again. Requires deploy write access and completed MFA.
   * @returns RoutePrioritiesResponse The effective route priorities after the reset.
   * @throws ApiError
   */
  public static resetRoutePriorities({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<RoutePrioritiesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/route-priorities',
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
   * Read an app's stored verification contract.
   * Returns the gregale.verify.yaml contract (as JSON) that production deployments of the app are checked against before they take traffic. 404 when no contract is stored or the verification-contracts capability is not released to the account. Requires app read access.
   * @returns VerificationContract The app's current verification contract.
   * @throws ApiError
   */
  public static getVerificationContract({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<VerificationContract> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/verification-contract',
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
      },
    });
  }
  /**
   * Store or replace an app's verification contract.
   * Validates and stores the contract. Every later production deployment runs its HTTP, MCP and read-only SQL checks against the candidate; a failing required check blocks promotion. expected_revision makes the write conditional: 0 creates only, a positive revision replaces only that revision, and a mismatch answers 409. Requires deploy write access.
   * @returns VerificationContract The verification contract after the write.
   * @throws ApiError
   */
  public static setVerificationContract({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: PutVerificationContractRequest,
  }): CancelablePromise<VerificationContract> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/verification-contract',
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
   * Delete an app's verification contract.
   * Removes the stored contract; later deployments promote on the platform smoke alone. expected_revision makes the delete conditional and a mismatch answers 409. Requires deploy write access.
   * @returns void
   * @throws ApiError
   */
  public static deleteVerificationContract({
    slug,
    expectedRevision,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Delete only if the stored contract is at this revision.
     */
    expectedRevision?: number,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/verification-contract',
      path: {
        'slug': slug,
      },
      query: {
        'expected_revision': expectedRevision,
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
   * Read observed route budgets for the fully serving production deployment.
   * Read-only evaluation of two closed UTC minute windows with a 30 second ingestion allowance. Selects the sole fully serving default-scope live deployment; split, incomplete, sparse or unavailable context is unknown. Errors require 20 represented requests and at least two errors to confirm a budget violation; latency requires 100 requests per window. Both windows must start after configuration and serving anchors. If customer_group_by is configured, the same budgets are evaluated per observed request-time identity and sustained cohort violations can make the overall result violated. Customer identities are redacted by default; customer_details=true explicitly includes observed tenant or consumer UUIDs. Coverage is observed_only, not an SLO or full capture. Does not create incidents or change traffic.
   * @returns RouteMonitorReport Current observed production route budget evaluation.
   * @throws ApiError
   */
  public static getRouteMonitorReport({
    slug,
    customerDetails = false,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Explicitly include request-time tenant or consumer UUIDs when customer_group_by is configured. Defaults to false.
     */
    customerDetails?: boolean,
  }): CancelablePromise<RouteMonitorReport> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-monitor/report',
      path: {
        'slug': slug,
      },
      query: {
        'customer_details': customerDetails,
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
   * Evaluate proposed route budgets against recent production traffic without saving them.
   * Read-only evaluation of proposed absolute budgets against the two latest closed UTC minute windows for the sole fully serving default-scope deployment. Requires app read access and completed MFA. Uses the deployment and rollout observation anchors, but not the saved monitor update anchor, because the proposal has not been saved. If the proposal groups by customer, customer IDs are redacted by default. Saving changed configuration resets its observation anchor, so this preview is current evidence and not a prediction of the first post-save report. Violated and unknown findings return 200; no configuration, incident or traffic state is changed. Body limit is 16 KiB.
   * @returns RouteMonitorPreview Read-only evaluation of the proposed budgets and saved revision used for comparison.
   * @throws ApiError
   */
  public static previewRouteMonitor({
    slug,
    requestBody,
    customerDetails = false,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: PreviewRouteMonitorRequest,
    /**
     * Explicitly include observed tenant or consumer UUIDs when customer_group_by is selected. Defaults to false.
     */
    customerDetails?: boolean,
  }): CancelablePromise<RouteMonitorPreview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/route-monitor/preview',
      path: {
        'slug': slug,
      },
      query: {
        'customer_details': customerDetails,
      },
      body: requestBody,
      mediaType: 'application/json',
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
   * List bounded saved production route incidents.
   * Requires app read access, completed MFA and current request telemetry entitlement. Returns opening reports and bounded saved redacted debugger evidence. History retains the active incident plus the newest 100 closed incidents within 8 MiB. Pruned or foreign cursors return not found.
   * @returns RouteMonitorIncidentPage One bounded page of retained production route incidents.
   * @throws ApiError
   */
  public static listRouteMonitorIncidents({
    slug,
    limit = 5,
    before,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Maximum incidents to return.
     */
    limit?: number,
    /**
     * Page before this owned retained incident UUID.
     */
    before?: string,
  }): CancelablePromise<RouteMonitorIncidentPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-monitor/incidents',
      path: {
        'slug': slug,
      },
      query: {
        'limit': limit,
        'before': before,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        402: `Listing saved production incidents requires current telemetry entitlement.`,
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
   * Read saved route regression evidence.
   * Returns the first saved comparison and bounded material updates for an app's route regression. Saved path counts remain available after request retention expires.
   * @returns RouteRegressionEvidence Saved route regression evidence.
   * @throws ApiError
   */
  public static getRouteRegressionEvidence({
    slug,
    incident,
    customerDetails = false,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Regression incident ID.
     */
    incident: string,
    /**
     * Include retained customer identities and their samples for this app-scoped request.
     */
    customerDetails?: boolean,
  }): CancelablePromise<RouteRegressionEvidence> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-monitor/regressions/{incident}',
      path: {
        'slug': slug,
        'incident': incident,
      },
      query: {
        'customer_details': customerDetails,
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
   * Read the opening evidence and closure of one saved production route incident.
   * Requires app read access, completed MFA and current request telemetry entitlement. Opening windows, deployment, commit, budgets, request references and dependency summaries are captured when the worker opens the incident. Recovered means comparable healthy windows for all selected budgets and all customers recorded as violating during the incident; superseded means context changed and never emits recovery. Customer identities are redacted by default; customer_details=true explicitly includes saved request-time tenant or consumer UUIDs. Debugger links recheck current retention and authorization.
   * @returns RouteMonitorIncident Saved production incident opening evidence and closure.
   * @throws ApiError
   */
  public static getRouteMonitorIncident({
    slug,
    incident,
    customerDetails = false,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Owned retained production route incident UUID.
     */
    incident: string,
    /**
     * Explicitly include saved request-time tenant or consumer UUIDs when customer_group_by is configured. Defaults to false.
     */
    customerDetails?: boolean,
  }): CancelablePromise<RouteMonitorIncident> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-monitor/incidents/{incident}',
      path: {
        'slug': slug,
        'incident': incident,
      },
      query: {
        'customer_details': customerDetails,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        402: `Inspecting this saved production incident requires current telemetry entitlement.`,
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
   * Read critical telemetry routes, guard mode and revision.
   * Defaults to report mode with no selected routes and revision 0. Requires apps:read or admin and completed MFA. Applies to subsequent traffic increases of an existing canary.
   * @returns RouteHealthGate Current app canary route gate.
   * @throws ApiError
   */
  public static getRouteHealthGate({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<RouteHealthGate> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-health/gate',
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
   * Save exact route selectors and guard mode with a revision check.
   * Requires deploy:write or admin and completed MFA. Enforce mode requires traffic split and request telemetry entitlement, and at least one selected route. Maximum 20 distinct exact normalized telemetry method/path selectors. Optional max_p95_ms enables an absolute latency budget; check_latency enables the independent relative slowdown check. expected_revision is mandatory; use 0 initially. Identical configuration is a no-op after checking the revision. Changing selectors, latency checks or mode resets the observation anchor. Request body limit is 16 KiB.
   * @returns RouteHealthGate Updated or unchanged gate configuration.
   * @throws ApiError
   */
  public static setRouteHealthGate({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SetRouteHealthGateRequest,
  }): CancelablePromise<RouteHealthGate> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/route-health/gate',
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
        409: `Configuration revision changed.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Compare observed critical route errors and optional p95 latency for candidate and stable deployments.
   * Requires apps:read or admin and completed MFA. Compares exact normalized telemetry labels and weighted counts in two consecutive closed UTC minute windows, behind a 30 second ingestion allowance. Error checks need 20 represented requests on each deployment per window. Selected latency checks need 100, with p95 estimates weighted by collapsed telemetry counts. A positive max_p95_ms is an absolute candidate budget; check_latency independently checks for at least 1.5 times stable p95 and at least 100 ms additional latency. Each signal is confirmed independently across both windows. Both windows must begin after the current stage and latest configuration update. Missing, sparse, ambiguous or unavailable evidence is unknown. Coverage is observed_only; full capture and requests dropped before storage cannot be established. Enforce mode holds subsequent advances unless every selected route is healthy. This read does not change traffic; the configured recovery action is evaluated separately by the canary worker. Stable deployment is the sole other live serving deployment in the same scope.
   * @returns RouteHealthReport Current observation evidence, identities and route verdicts.
   * @throws ApiError
   */
  public static getRouteHealthReport({
    slug,
    deployment,
    customers = false,
    customerGroupBy,
    customerDetails = false,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Owned canary deployment UUID whose current critical-route telemetry is compared with its serving predecessor.
     */
    deployment: string,
    /**
     * Include advisory customer health cohorts. Never changes aggregate health or rollout decisions.
     */
    customers?: boolean,
    /**
     * Request-time identity dimension. Requires customers=true. Tenant is the default; consumer groups API consumers independently.
     */
    customerGroupBy?: 'tenant' | 'consumer',
    /**
     * Include scoped customer UUIDs. Requires customers=true. IDs are omitted by default.
     */
    customerDetails?: boolean,
  }): CancelablePromise<RouteHealthReport> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-health/deployments/{deployment}',
      path: {
        'slug': slug,
        'deployment': deployment,
      },
      query: {
        'customers': customers,
        'customer_group_by': customerGroupBy,
        'customer_details': customerDetails,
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
   * Compare the active canary and stable latency budget impact.
   * Compares up to 30 settled whole minutes in the active production
   * canary step. Uses retained production requests that participated in
   * rollout routing. For each exact route and method, matches minutes
   * with traffic on both deployments and applies each stable minute's
   * breach rate to its canary traffic. May return bounded estimates when
   * a retained bucket spans the requested budget. Routes are ordered by
   * the lower bound of estimated excess breaches. This read is advisory.
   *
   * @returns CanaryImpactResponse Canary impact and the status of the matched sample.
   * @throws ApiError
   */
  public static getCanaryImpact({
    slug,
    deployment,
    budgetMs = 500,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Canary deployment ID.
     */
    deployment: string,
    /**
     * Latency budget in milliseconds the canary comparison counts breaches against.
     */
    budgetMs?: number,
  }): CancelablePromise<CanaryImpactResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-health/deployments/{deployment}/impact',
      path: {
        'slug': slug,
        'deployment': deployment,
      },
      query: {
        'budget_ms': budgetMs,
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
   * Investigate route errors or latency using retained request evidence.
   * Requires app read access, completed MFA and request telemetry entitlement. Aggregate report, selected finding and bounded examples share one read-only repeatable-read snapshot, exact candidate/stable pair and closed health windows. The default errors signal selects all 5xx or a watched status code. Latency requires a configured latency check and status_code zero, includes successful responses, and compares retained dependency, guest and wake timings separately from full route p95. Optional customer selection uses recorded tenant or consumer attribution, including identities outside the customer report cap and revoked consumers. Customer UUID input explicitly includes the selected ID; other customer identities are excluded. Counts preserve publisher weights; examples are telemetry rows and may represent multiple requests. Trace links do not guarantee retained spans. This diagnostic read changes no rollout state and includes no payloads, credentials, request headers or raw URLs.
   * @returns RouteHealthInvestigation Current health evidence and bounded metadata references for the requested signal.
   * @throws ApiError
   */
  public static getRouteHealthInvestigation({
    slug,
    deployment,
    method,
    path,
    signal,
    statusCode = 0,
    customerGroupBy,
    customerId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Owned in-flight candidate deployment to investigate against its serving stable revision.
     */
    deployment: string,
    /**
     * Exact configured HTTP method for the normalized telemetry label.
     */
    method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'HEAD' | 'OPTIONS',
    /**
     * Exact configured normalized route path, without a method prefix or expanded parameters.
     */
    path: string,
    /**
     * Errors is the default. Latency requires check_latency or a positive max_p95_ms and cannot be combined with a nonzero status_code.
     */
    signal?: 'errors' | 'latency',
    /**
     * Zero compares all 5xx responses; a nonzero code must be selected in this route's watch_statuses.
     */
    statusCode?: 0 | 401 | 403 | 404 | 422 | 429,
    /**
     * Recorded identity dimension for a selected customer UUID. Requires customer_id; defaults to tenant when supplied.
     */
    customerGroupBy?: 'tenant' | 'consumer',
    /**
     * Canonical UUID of an owned tenant or app consumer. Selection explicitly exposes this UUID in the investigation.
     */
    customerId?: string,
  }): CancelablePromise<RouteHealthInvestigation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-health/deployments/{deployment}/investigation',
      path: {
        'slug': slug,
        'deployment': deployment,
      },
      query: {
        'method': method,
        'path': path,
        'signal': signal,
        'status_code': statusCode,
        'customer_group_by': customerGroupBy,
        'customer_id': customerId,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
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
   * Explain saved canary route health decisions with an immutable timeline.
   * Requires apps:read or admin and completed MFA. Available after plan downgrade and rollout completion. Only real advance evaluations with selected routes create snapshots; reads never create history. Identical retries reuse the original decision. Retains the newest 100 entries within 4 MiB per deployment, with each encoded entry bounded to 64 KiB. Pages are newest first by checked_at and id. A missing, foreign or pruned cursor returns 404. Historical evidence does not establish current health or continuous incident duration.
   * @returns RouteHealthHistoryPage Saved decision page; entries is empty when no evaluations have been saved.
   * @throws ApiError
   */
  public static listRouteHealthHistory({
    slug,
    deployment,
    limit = 5,
    before,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Deployment UUID whose retained canary route-health decisions are listed.
     */
    deployment: string,
    /**
     * Maximum number of saved health decisions to return in this page; defaults to 5 and cannot exceed 10.
     */
    limit?: number,
    /**
     * Retained decision UUID from this deployment; excludes this entry and every newer entry.
     */
    before?: string,
  }): CancelablePromise<RouteHealthHistoryPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-health/deployments/{deployment}/history',
      path: {
        'slug': slug,
        'deployment': deployment,
      },
      query: {
        'limit': limit,
        'before': before,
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
   * Read the exact observations and thresholds behind a retained rollout decision.
   * Requires apps:read or admin and completed MFA. Account, app and deployment scoped. Available after plan downgrade and rollout completion. Returns 404 for a missing, foreign or pruned decision. Reads never evaluate telemetry or change traffic. Allowed entries committed with the traffic transaction; blocked entries preserve only the held evaluation. Later failed traffic transactions leave no allowed snapshot.
   * @returns RouteHealthHistoryEntry Immutable saved decision, including error and latency evidence and observation context.
   * @throws ApiError
   */
  public static getRouteHealthHistoryEntry({
    slug,
    deployment,
    decisionId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Deployment UUID that owns the requested saved canary health decision.
     */
    deployment: string,
    /**
     * Retained health decision UUID identifying the exact rollout evaluation evidence to retrieve.
     */
    decisionId: string,
  }): CancelablePromise<RouteHealthHistoryEntry> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-health/deployments/{deployment}/history/{decision_id}',
      path: {
        'slug': slug,
        'deployment': deployment,
        'decision_id': decisionId,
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
   * Read canary route gate mode and revision.
   * Defaults to report mode and revision 0. Requires apps:read or admin and completed MFA. Gates route-requirements evidence on canary advances and lifecycle declarations on production traffic increases, including initial activation and ordinary cutovers. Dark staging, validated abort and automatic incident recovery remain available.
   * @returns CanaryRouteGate Current saved route-requirements gate mode and revision.
   * @throws ApiError
   */
  public static getCanaryRouteGate({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<CanaryRouteGate> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-requirements/gate',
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
   * Set report or enforce mode with a gate revision check.
   * Requires deploy:write or admin and completed MFA. Enforce mode requires saved route requirements and a plan with canaries and captured endpoint discovery. Report mode remains available after downgrade. expected_revision is mandatory; use 0 initially. Identical mode is a no-op after checking the revision.
   * @returns CanaryRouteGate Saved or unchanged canary route-requirements gate configuration.
   * @throws ApiError
   */
  public static setCanaryRouteGate({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SetCanaryRouteGateRequest,
  }): CancelablePromise<CanaryRouteGate> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/route-requirements/gate',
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
        409: `Gate revision changed or route requirements are missing.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read the latest automatic route check and freshness.
   * Read queue state and the latest stored deployment verdict in a consistent snapshot. Freshness compares current intent revision/hash, capture hash/truncation and configuration hash. A historical satisfied result can be stale. Requires apps:read or admin, completed MFA and current captured endpoint discovery entitlement. Does not run a new check or gate deployment.
   * @returns AutomaticRouteCheck Latest stored verdict with current queue and freshness state.
   * @throws ApiError
   */
  public static getAutomaticRouteCheck({
    slug,
    deployment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * App-owned captured deployment UUID whose latest automatic requirement check and freshness are requested.
     */
    deployment: string,
  }): CancelablePromise<AutomaticRouteCheck> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-requirements/checks/{deployment}',
      path: {
        'slug': slug,
        'deployment': deployment,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        402: `Current plan does not include captured endpoint discovery.`,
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
   * List retained route check history.
   * Read bounded completed evidence newest first. Retains at most 20 entries and 64 MiB of encoded history per deployment. A missing/pruned cursor returns 404. Requires app read access, completed MFA and current captured endpoint discovery entitlement. Historical satisfied evidence cannot satisfy a current deployment gate.
   * @returns RouteCheckHistoryPage Retained completed checks and optional next cursor.
   * @throws ApiError
   */
  public static listRouteCheckHistory({
    slug,
    deployment,
    limit = 5,
    before,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Captured deployment UUID whose retained route requirement check history is listed.
     */
    deployment: string,
    /**
     * Maximum number of completed requirement-check summaries in this page; defaults to 5 with a maximum of 10.
     */
    limit?: number,
    /**
     * Retained check UUID from this deployment; return only older entries and exclude the selected entry.
     */
    before?: string,
  }): CancelablePromise<RouteCheckHistoryPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-requirements/checks/{deployment}/history',
      path: {
        'slug': slug,
        'deployment': deployment,
      },
      query: {
        'limit': limit,
        'before': before,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        402: `Current plan lacks the captured endpoint discovery entitlement required to list route check history.`,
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
   * Read one retained immutable route check.
   * Read the exact completion identified by a change notification. Missing or expired evidence returns 404. Requires app read access, completed MFA and current captured endpoint discovery entitlement. Historical evidence does not establish current safety.
   * @returns RouteCheckHistoryEntry Retained immutable check and finding changes.
   * @throws ApiError
   */
  public static getRouteCheckHistoryEntry({
    slug,
    deployment,
    checkId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Captured deployment UUID that owns the requested historical route requirement check.
     */
    deployment: string,
    /**
     * Retained completed check UUID selecting the exact immutable requirement and finding-change evidence.
     */
    checkId: string,
  }): CancelablePromise<RouteCheckHistoryEntry> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-requirements/checks/{deployment}/history/{check_id}',
      path: {
        'slug': slug,
        'deployment': deployment,
        'check_id': checkId,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        402: `Reading retained requirement-check evidence requires captured endpoint discovery on the current plan.`,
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
   * Queue a current route check for one deployment.
   * Accept an empty body and durably queue current saved intent, capture and policy evaluation. Coalesces with pending work and resets a failed retry. Requires apps:read or admin, completed MFA and captured endpoint discovery entitlement. This action changes no gateway policy and makes no application requests. Poll getAutomaticRouteCheck for completion.
   * @returns any Durable check queued or existing pending check retained.
   * @throws ApiError
   */
  public static refreshAutomaticRouteCheck({
    slug,
    deployment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * App-owned captured deployment UUID to queue for automatic route requirements reevaluation.
     */
    deployment: string,
  }): CancelablePromise<{
    app_id: string;
    deployment_id: string;
    status: 'queued';
  }> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/route-requirements/checks/{deployment}/refresh',
      path: {
        'slug': slug,
        'deployment': deployment,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        402: `The current plan cannot queue route requirement reevaluation because captured endpoint discovery is unavailable.`,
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
   * plan route policy.
   * Read a consistent app policy snapshot and propose throttle and budget changes for concrete requests or captured route groups. Group plans bind an app-owned captured deployment contract and report full inventory impact. Requires apps:read or admin and completed MFA. This POST only reads configuration.
   * @returns RoutePolicyPlan Consistent policy snapshot with proposed rule changes and before/after coverage.
   * @throws ApiError
   */
  public static planRoutePolicy({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: RoutePolicyPlanRequest,
  }): CancelablePromise<RoutePolicyPlan> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/route-policy/plan',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed. Invalid or oversized route requirements document.`,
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
   * apply route policy.
   * Recompute the reviewed fingerprint under account, app, and rule locks, plus deployment and captured-contract locks for group plans. Commit all changes and a durable receipt in one transaction. Requires deploy:write or admin and completed MFA. The same idempotency key and request recover the original receipt after a lost response. Gateway state is a separate observation; converging or unknown does not undo a committed receipt.
   * @returns RoutePolicyApplyResponse Committed transaction receipt and gateway acknowledgment observation.
   * @throws ApiError
   */
  public static applyRoutePolicy({
    slug,
    idempotencyKey,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Stable retry key, retained with the receipt for the app lifetime. Reuse with a different request returns conflict.
     */
    idempotencyKey: string,
    requestBody: RoutePolicyApplyRequest,
  }): CancelablePromise<RoutePolicyApplyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/route-policy/apply',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed. Missing confirmation, invalid fingerprint, or invalid retry key.`,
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
   * get route policyReceipt.
   * Recover the committed rule IDs and configuration verification for this owned app. The receipt is historical evidence, not a fresh live policy or gateway check.
   * @returns RoutePolicyReceipt Historical configuration verification and real rule IDs.
   * @throws ApiError
   */
  public static getRoutePolicyReceipt({
    slug,
    receiptId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Durable route policy receipt ID.
     */
    receiptId: string,
  }): CancelablePromise<RoutePolicyReceipt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/route-policy/receipts/{receipt_id}',
      path: {
        'slug': slug,
        'receipt_id': receiptId,
      },
      errors: {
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
   * List the lifecycle timeline for one sidecar.
   * Oldest-first (forward narrative). Returns the sidecar's init-exit,
   * restart, and health-transition frames. The `latest` field is the
   * most recent `wake.sidecar_health` status (`starting`, `healthy`,
   * `unhealthy`, `restarting`, `failed`, `ready`, or `unready`) when one is available.
   *
   * The endpoint is a sub-resource of `/v1/apps/{slug}` and uses the
   * same MFA, scope, per-app rate-limit, and Hobby+ observability gates
   * as the wake timeline. Cross-account rows are dropped by verifying
   * every event's `data.app_id` against the slug's resolved app.
   *
   * @returns SidecarTimelineResponse Sidecar lifecycle frames and the latest health snapshot.
   * @throws ApiError
   */
  public static listSidecarTimeline({
    slug,
    sidecarName,
    since,
    limit = 200,
  }: {
    /**
     * App slug that owns this sidecar timeline (lowercase, kebab-case; per-account unique).
     */
    slug: string,
    /**
     * The sidecar name from the app deployment's sidecar set.
     */
    sidecarName: string,
    /**
     * Only return rows with `at > since` (RFC 3339).
     */
    since?: string,
    /**
     * Max frames to return. Values above 1000 are rejected.
     */
    limit?: number,
  }): CancelablePromise<SidecarTimelineResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/sidecars/{sidecar_name}/timeline',
      path: {
        'slug': slug,
        'sidecar_name': sidecarName,
      },
      query: {
        'since': since,
        'limit': limit,
      },
      errors: {
        400: `Malformed query parameter — \`since\` is not RFC 3339 or \`limit\` is out of range.`,
        401: `code: unauthorized`,
        402: `code: plan_per_app_metrics_not_allowed — the account plan does not include per-app metrics or wake narratives; upgrade to Hobby or above.`,
        404: `No such app (slug) or sidecar timeline is unknown.`,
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
