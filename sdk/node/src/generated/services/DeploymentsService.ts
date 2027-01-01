/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AcceptVisualCheckRequest } from '../models/AcceptVisualCheckRequest.js';
import type { ActivateManagedPostgresMigrationRequest } from '../models/ActivateManagedPostgresMigrationRequest.js';
import type { ActiveProductionRollout } from '../models/ActiveProductionRollout.js';
import type { AdvanceCanaryRequest } from '../models/AdvanceCanaryRequest.js';
import type { APISandboxApprovalCheck } from '../models/APISandboxApprovalCheck.js';
import type { APISandboxApprovalChecksResponse } from '../models/APISandboxApprovalChecksResponse.js';
import type { APISandboxComparisonReport } from '../models/APISandboxComparisonReport.js';
import type { APISandboxComparisonRequest } from '../models/APISandboxComparisonRequest.js';
import type { APISandboxComparisonsResponse } from '../models/APISandboxComparisonsResponse.js';
import type { APISandboxCreateRequest } from '../models/APISandboxCreateRequest.js';
import type { APISandboxInviteResponse } from '../models/APISandboxInviteResponse.js';
import type { APISandboxLibraryScenario } from '../models/APISandboxLibraryScenario.js';
import type { APISandboxLibraryScenarioSaveRequest } from '../models/APISandboxLibraryScenarioSaveRequest.js';
import type { APISandboxListResponse } from '../models/APISandboxListResponse.js';
import type { APISandboxPartnerInviteResponse } from '../models/APISandboxPartnerInviteResponse.js';
import type { APISandboxReceiverCredentials } from '../models/APISandboxReceiverCredentials.js';
import type { APISandboxReceiverInvite } from '../models/APISandboxReceiverInvite.js';
import type { APISandboxReceiverInviteRequest } from '../models/APISandboxReceiverInviteRequest.js';
import type { APISandboxReceiverOutcome } from '../models/APISandboxReceiverOutcome.js';
import type { APISandboxReceiverProof } from '../models/APISandboxReceiverProof.js';
import type { APISandboxReceiverURL } from '../models/APISandboxReceiverURL.js';
import type { APISandboxResponse } from '../models/APISandboxResponse.js';
import type { APISandboxRunReport } from '../models/APISandboxRunReport.js';
import type { APISandboxRunRequest } from '../models/APISandboxRunRequest.js';
import type { APISandboxRunShareResponse } from '../models/APISandboxRunShareResponse.js';
import type { APISandboxRunsResponse } from '../models/APISandboxRunsResponse.js';
import type { APISandboxScenarioDraft } from '../models/APISandboxScenarioDraft.js';
import type { APISandboxScenarioLibraryResponse } from '../models/APISandboxScenarioLibraryResponse.js';
import type { APISandboxScenarioResponse } from '../models/APISandboxScenarioResponse.js';
import type { APISandboxScenarioSaveRequest } from '../models/APISandboxScenarioSaveRequest.js';
import type { APISandboxSuiteResponse } from '../models/APISandboxSuiteResponse.js';
import type { APISandboxSuiteRunReport } from '../models/APISandboxSuiteRunReport.js';
import type { APISandboxSuiteRunRequest } from '../models/APISandboxSuiteRunRequest.js';
import type { APISandboxSuiteRunsResponse } from '../models/APISandboxSuiteRunsResponse.js';
import type { APISandboxSuiteSaveRequest } from '../models/APISandboxSuiteSaveRequest.js';
import type { AppRollbackProtection } from '../models/AppRollbackProtection.js';
import type { AppRollbackProtectionRequest } from '../models/AppRollbackProtectionRequest.js';
import type { AppRollbackTargets } from '../models/AppRollbackTargets.js';
import type { AppRollbackUndoPreview } from '../models/AppRollbackUndoPreview.js';
import type { AppRollbackUndoRequest } from '../models/AppRollbackUndoRequest.js';
import type { BindingCheckFinding } from '../models/BindingCheckFinding.js';
import type { BindingPromotionRequest } from '../models/BindingPromotionRequest.js';
import type { BindingPromotionResponse } from '../models/BindingPromotionResponse.js';
import type { BuildListResponse } from '../models/BuildListResponse.js';
import type { BuildProvenanceResponse } from '../models/BuildProvenanceResponse.js';
import type { BuildResponse } from '../models/BuildResponse.js';
import type { CanaryAdvanceResponse } from '../models/CanaryAdvanceResponse.js';
import type { CancelDeploymentRequest } from '../models/CancelDeploymentRequest.js';
import type { ClearObsoleteReport } from '../models/ClearObsoleteReport.js';
import type { CreateDatabaseSwitchRequest } from '../models/CreateDatabaseSwitchRequest.js';
import type { CreateDeploymentRequest } from '../models/CreateDeploymentRequest.js';
import type { CreatePreviewCommentLinkRequest } from '../models/CreatePreviewCommentLinkRequest.js';
import type { CreatePreviewTestRequest } from '../models/CreatePreviewTestRequest.js';
import type { CreateReleaseFreezeRequest } from '../models/CreateReleaseFreezeRequest.js';
import type { CreateReleaseGateRequest } from '../models/CreateReleaseGateRequest.js';
import type { CreateReleaseNotesSummaryRequest } from '../models/CreateReleaseNotesSummaryRequest.js';
import type { DatabaseRestoreSwitchPreview } from '../models/DatabaseRestoreSwitchPreview.js';
import type { DatabaseSwitch } from '../models/DatabaseSwitch.js';
import type { DatabaseSwitchList } from '../models/DatabaseSwitchList.js';
import type { DecideReleaseApprovalRequest } from '../models/DecideReleaseApprovalRequest.js';
import type { DeploymentAliasListResponse } from '../models/DeploymentAliasListResponse.js';
import type { DeploymentAliasResponse } from '../models/DeploymentAliasResponse.js';
import type { DeploymentCheckPolicy } from '../models/DeploymentCheckPolicy.js';
import type { DeploymentCheckRetry } from '../models/DeploymentCheckRetry.js';
import type { DeploymentCheckRetryRequest } from '../models/DeploymentCheckRetryRequest.js';
import type { DeploymentCronStagingRequest } from '../models/DeploymentCronStagingRequest.js';
import type { DeploymentCronStagingSnapshot } from '../models/DeploymentCronStagingSnapshot.js';
import type { DeploymentListResponse } from '../models/DeploymentListResponse.js';
import type { DeploymentPreviewURL } from '../models/DeploymentPreviewURL.js';
import type { DeploymentPromotionReceipt } from '../models/DeploymentPromotionReceipt.js';
import type { DeploymentRebuild } from '../models/DeploymentRebuild.js';
import type { DeploymentRebuildRequest } from '../models/DeploymentRebuildRequest.js';
import type { DeploymentResponse } from '../models/DeploymentResponse.js';
import type { DeploymentResponseCheckCapabilities } from '../models/DeploymentResponseCheckCapabilities.js';
import type { DeploymentResponseCheckRequest } from '../models/DeploymentResponseCheckRequest.js';
import type { DeploymentResponseCheckResult } from '../models/DeploymentResponseCheckResult.js';
import type { DeploymentRuntimeResponse } from '../models/DeploymentRuntimeResponse.js';
import type { DeploymentStageState } from '../models/DeploymentStageState.js';
import type { DeploymentStagingReceipt } from '../models/DeploymentStagingReceipt.js';
import type { DeploymentStagingRequest } from '../models/DeploymentStagingRequest.js';
import type { DeploymentStagingSnapshot } from '../models/DeploymentStagingSnapshot.js';
import type { DeploymentSubmissionReceipt } from '../models/DeploymentSubmissionReceipt.js';
import type { DeploymentSummaryResponse } from '../models/DeploymentSummaryResponse.js';
import type { EventRecoveryItems } from '../models/EventRecoveryItems.js';
import type { EventRecoveryJob } from '../models/EventRecoveryJob.js';
import type { EventReplayBackfillJobResponse } from '../models/EventReplayBackfillJobResponse.js';
import type { EventReplayBackfillRetryResponse } from '../models/EventReplayBackfillRetryResponse.js';
import type { ImageBase } from '../models/ImageBase.js';
import type { LatestDeploymentsByAppResponse } from '../models/LatestDeploymentsByAppResponse.js';
import type { ListDeploymentAuditResponse } from '../models/ListDeploymentAuditResponse.js';
import type { ListReleaseApprovalsResponse } from '../models/ListReleaseApprovalsResponse.js';
import type { ListReleaseFreezesResponse } from '../models/ListReleaseFreezesResponse.js';
import type { ListReleaseGatesResponse } from '../models/ListReleaseGatesResponse.js';
import type { MigrationCheck } from '../models/MigrationCheck.js';
import type { MigrationDatabaseSwitch } from '../models/MigrationDatabaseSwitch.js';
import type { MigrationDatabaseSwitchList } from '../models/MigrationDatabaseSwitchList.js';
import type { PostgresRestoreSwitchStatus } from '../models/PostgresRestoreSwitchStatus.js';
import type { PostgresRestoreSwitchVerification } from '../models/PostgresRestoreSwitchVerification.js';
import type { PreparedCachePromotionRequest } from '../models/PreparedCachePromotionRequest.js';
import type { PreviewComment } from '../models/PreviewComment.js';
import type { PreviewCommentLink } from '../models/PreviewCommentLink.js';
import type { PreviewCommentLinksRevoked } from '../models/PreviewCommentLinksRevoked.js';
import type { PreviewCommentList } from '../models/PreviewCommentList.js';
import type { PreviewReleaseLookup } from '../models/PreviewReleaseLookup.js';
import type { PreviewTest } from '../models/PreviewTest.js';
import type { PreviewTester } from '../models/PreviewTester.js';
import type { PreviewTestList } from '../models/PreviewTestList.js';
import type { Problem } from '../models/Problem.js';
import type { ProductionReplay } from '../models/ProductionReplay.js';
import type { ProductionReplayComparison } from '../models/ProductionReplayComparison.js';
import type { ProductionReplayComparisonRequest } from '../models/ProductionReplayComparisonRequest.js';
import type { ProductionReplayDraft } from '../models/ProductionReplayDraft.js';
import type { ProductionReplayDraftCheck } from '../models/ProductionReplayDraftCheck.js';
import type { ProductionReplayDraftPlan } from '../models/ProductionReplayDraftPlan.js';
import type { ProductionReplayRepair } from '../models/ProductionReplayRepair.js';
import type { ProductionReplayRequest } from '../models/ProductionReplayRequest.js';
import type { ProductionRolloutHistory } from '../models/ProductionRolloutHistory.js';
import type { ProfileCanaryGateDecision } from '../models/ProfileCanaryGateDecision.js';
import type { PromotionRepairPatchRequest } from '../models/PromotionRepairPatchRequest.js';
import type { PromotionRepairPatchRun } from '../models/PromotionRepairPatchRun.js';
import type { PromotionRepairSubmission } from '../models/PromotionRepairSubmission.js';
import type { PromotionServingVerification } from '../models/PromotionServingVerification.js';
import type { PromotionServingVerificationRequest } from '../models/PromotionServingVerificationRequest.js';
import type { RecordReleaseOutcomeCheckRequest } from '../models/RecordReleaseOutcomeCheckRequest.js';
import type { RecoverRolloutRequest } from '../models/RecoverRolloutRequest.js';
import type { RegressionIncidentRepair } from '../models/RegressionIncidentRepair.js';
import type { RegressionRepairRegistration } from '../models/RegressionRepairRegistration.js';
import type { RegressionRollbackVerificationRequest } from '../models/RegressionRollbackVerificationRequest.js';
import type { ReleaseApprovalPolicy } from '../models/ReleaseApprovalPolicy.js';
import type { ReleaseApprovalStatus } from '../models/ReleaseApprovalStatus.js';
import type { ReleaseAutomation } from '../models/ReleaseAutomation.js';
import type { ReleaseDiff } from '../models/ReleaseDiff.js';
import type { ReleaseDiffActivationPage } from '../models/ReleaseDiffActivationPage.js';
import type { ReleaseEfficiencyResponse } from '../models/ReleaseEfficiencyResponse.js';
import type { ReleaseEventExecutionRecoveryPreview } from '../models/ReleaseEventExecutionRecoveryPreview.js';
import type { ReleaseEventHandlerCheck } from '../models/ReleaseEventHandlerCheck.js';
import type { ReleaseEventRecoveryPreview } from '../models/ReleaseEventRecoveryPreview.js';
import type { ReleaseEventRecoveryRequest } from '../models/ReleaseEventRecoveryRequest.js';
import type { ReleaseEventRoutingHandlerFollowupPreview } from '../models/ReleaseEventRoutingHandlerFollowupPreview.js';
import type { ReleaseEventRoutingHandlerFollowupRequest } from '../models/ReleaseEventRoutingHandlerFollowupRequest.js';
import type { ReleaseEventRoutingHandlerRetrySelection } from '../models/ReleaseEventRoutingHandlerRetrySelection.js';
import type { ReleaseEventRoutingHandlerRetrySelectionPage } from '../models/ReleaseEventRoutingHandlerRetrySelectionPage.js';
import type { ReleaseEventRoutingHandlerRetrySelectionRequest } from '../models/ReleaseEventRoutingHandlerRetrySelectionRequest.js';
import type { ReleaseEventRoutingImpact } from '../models/ReleaseEventRoutingImpact.js';
import type { ReleaseEventRoutingReceiptEvidence } from '../models/ReleaseEventRoutingReceiptEvidence.js';
import type { ReleaseEventRoutingReceiptWatch } from '../models/ReleaseEventRoutingReceiptWatch.js';
import type { ReleaseEventRoutingReceiptWatchRequest } from '../models/ReleaseEventRoutingReceiptWatchRequest.js';
import type { ReleaseEventRoutingRecoveryPreview } from '../models/ReleaseEventRoutingRecoveryPreview.js';
import type { ReleaseEventRoutingRecoveryRetryRequest } from '../models/ReleaseEventRoutingRecoveryRetryRequest.js';
import type { ReleaseEventRoutingRecoveryStatus } from '../models/ReleaseEventRoutingRecoveryStatus.js';
import type { ReleaseEventRoutingRetryBatch } from '../models/ReleaseEventRoutingRetryBatch.js';
import type { ReleaseEventRoutingRetryBatchHandlerRequest } from '../models/ReleaseEventRoutingRetryBatchHandlerRequest.js';
import type { ReleaseEventRoutingRetryBatchPage } from '../models/ReleaseEventRoutingRetryBatchPage.js';
import type { ReleaseEventRoutingRetryBatchRequest } from '../models/ReleaseEventRoutingRetryBatchRequest.js';
import type { ReleaseFreeze } from '../models/ReleaseFreeze.js';
import type { ReleaseFreezeStatus } from '../models/ReleaseFreezeStatus.js';
import type { ReleaseGate } from '../models/ReleaseGate.js';
import type { ReleaseNotes } from '../models/ReleaseNotes.js';
import type { ReleaseNotesDelivery } from '../models/ReleaseNotesDelivery.js';
import type { ReleaseNotesSummary } from '../models/ReleaseNotesSummary.js';
import type { ReleaseOutcomeCheck } from '../models/ReleaseOutcomeCheck.js';
import type { ReleaseRebuildLookup } from '../models/ReleaseRebuildLookup.js';
import type { ReleaseReport } from '../models/ReleaseReport.js';
import type { ReleaseTimeline } from '../models/ReleaseTimeline.js';
import type { RepairSubmissionApply } from '../models/RepairSubmissionApply.js';
import type { RepairSubmissionReport } from '../models/RepairSubmissionReport.js';
import type { ResourceStatus } from '../models/ResourceStatus.js';
import type { RetryDeploymentRequest } from '../models/RetryDeploymentRequest.js';
import type { RollbackDatabaseRestorePreview } from '../models/RollbackDatabaseRestorePreview.js';
import type { RollbackHealthRecheckRequest } from '../models/RollbackHealthRecheckRequest.js';
import type { RollbackOperation } from '../models/RollbackOperation.js';
import type { RollbackRequest } from '../models/RollbackRequest.js';
import type { RolloutTransitionResponse } from '../models/RolloutTransitionResponse.js';
import type { RuntimeUpgradePreviewResponse } from '../models/RuntimeUpgradePreviewResponse.js';
import type { ScanResult } from '../models/ScanResult.js';
import type { ScheduledRelease } from '../models/ScheduledRelease.js';
import type { ScheduledReleaseListResponse } from '../models/ScheduledReleaseListResponse.js';
import type { ScheduleReleaseRequest } from '../models/ScheduleReleaseRequest.js';
import type { SecretScanResult } from '../models/SecretScanResult.js';
import type { ServiceAbortReceipt } from '../models/ServiceAbortReceipt.js';
import type { SetDeploymentAliasRequest } from '../models/SetDeploymentAliasRequest.js';
import type { SetDeploymentCheckPolicyRequest } from '../models/SetDeploymentCheckPolicyRequest.js';
import type { SetPreviewTesterRequest } from '../models/SetPreviewTesterRequest.js';
import type { SetReleaseApprovalPolicyRequest } from '../models/SetReleaseApprovalPolicyRequest.js';
import type { SetReleaseAutomationRequest } from '../models/SetReleaseAutomationRequest.js';
import type { SetReleaseNotesDeliveryRequest } from '../models/SetReleaseNotesDeliveryRequest.js';
import type { SetVisualCheckRequest } from '../models/SetVisualCheckRequest.js';
import type { SourceRefDeployRequest } from '../models/SourceRefDeployRequest.js';
import type { SourceTarballDeployRequest } from '../models/SourceTarballDeployRequest.js';
import type { UnfinishedWork } from '../models/UnfinishedWork.js';
import type { UpdateDeploymentTrafficRequest } from '../models/UpdateDeploymentTrafficRequest.js';
import type { UpdatePreviewCommentRequest } from '../models/UpdatePreviewCommentRequest.js';
import type { VisualCheck } from '../models/VisualCheck.js';
import type { VisualCheckSettings } from '../models/VisualCheckSettings.js';
import type { WorkerRolloutObservation } from '../models/WorkerRolloutObservation.js';
import type { CancelablePromise } from '../core/CancelablePromise.js';
import { OpenAPI } from '../core/OpenAPI.js';
import { request as __request } from '../core/request.js';
export class DeploymentsService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * Count production releases, failed releases and the time to recover.
   * Counts releases by when they first took production traffic, and compares the period with the same number of days before it. A failed release was rolled back, or aborted after it took traffic.
   * @returns ReleaseReport The report.
   * @throws ApiError
   */
  public static getReleaseReport({
    app,
    days = 30,
  }: {
    /**
     * Report on one app. The default covers every app of the account.
     */
    app?: string,
    /**
     * Days in the period.
     */
    days?: number,
  }): CancelablePromise<ReleaseReport> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/release-report',
      query: {
        'app': app,
        'days': days,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * List deploy work left in progress, with the step that continues each item.
   * Requires read access. Lists first Git previews (only to a caller with personal workspace deploy access), releases that have not gone live, and live releases staged at 0%, split or rolling out that were never promoted, newest first, at most 50. Each item names its next step as an action, never a client command. This read never wakes an app, probes a deployment or contacts GitHub.
   * @returns UnfinishedWork Unfinished deploy work, newest first.
   * @throws ApiError
   */
  public static listUnfinished(): CancelablePromise<UnfinishedWork> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/unfinished',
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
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
   * List named deployment aliases for an app.
   * Returns customer-managed names that point to exact immutable deployment rows, with their stable routing hosts. Changing an alias does not alter production traffic.
   * @returns DeploymentAliasListResponse Alias names and their pinned deployment revisions.
   * @throws ApiError
   */
  public static listDeploymentAliases({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<DeploymentAliasListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployment-aliases',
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
   * Point a named alias at an immutable deployment.
   * The target must be a routable deployment that belongs to the app. This updates only the alias mapping; it does not shift production traffic. The alias name and app identifier must fit together in one DNS label.
   * @returns DeploymentAliasResponse Alias mapping after the update.
   * @throws ApiError
   */
  public static setDeploymentAlias({
    slug,
    name,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Lowercase DNS label for this app's stable revision alias.
     */
    name: string,
    requestBody: SetDeploymentAliasRequest,
  }): CancelablePromise<DeploymentAliasResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/deployment-aliases/{name}',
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
   * Remove a named deployment alias.
   * Removes the mapping only; deployments and production traffic are unchanged.
   * @returns void
   * @throws ApiError
   */
  public static deleteDeploymentAlias({
    slug,
    name,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Lowercase DNS label for this app's stable revision alias.
     */
    name: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/deployment-aliases/{name}',
      path: {
        'slug': slug,
        'name': name,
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
   * Read the HTTP cron set and its deployment staging revision.
   * Snapshots only HTTP scheduling intent for the owned app. Command crons,
   * execution progress and server-held original rows are excluded.
   * `environment` reads one non-production environment's manifest crons
   * and its own revision and latest deployment.
   *
   * @returns DeploymentCronStagingSnapshot The captured HTTP scheduling set.
   * @throws ApiError
   */
  public static getDeploymentCronStagingSnapshot({
    slug,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * A project environment of the app; omitted or `production` is production.
     */
    environment?: string,
  }): CancelablePromise<DeploymentCronStagingSnapshot> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployment-cron-staging',
      path: {
        'slug': slug,
      },
      query: {
        'environment': environment,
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
   * Prepare deferred cron activation or recover legacy cron staging.
   * Prepare retains active schedules until the accepted production release is
   * live and owns all traffic. Track_upload binds an owned upload for autonomous
   * recovery of cached committed submissions. Cancel fences an unsubmitted intent.
   * Repeating prepare reads its durable prepared, activated, conflict or discarded
   * status. Legacy stage/restore replaces the complete set under locks. Command
   * crons are preserved and count toward app and account quotas. The exact
   * app, unchanged latest deployment, revision, owner and canonical intent
   * guard staging and cleanup. Ordinary HTTP scheduling edits, including
   * same-value updates, invalidate ownership; scheduler firing and suspension
   * bookkeeping do not. Cleanup before a delayed stage fences it out. Accepted
   * or uncertain deployment submission must retain staging. No builds are
   * created; no unchecked fallback or HTTP response replay cache is used.
   * Recovery restores scheduling configuration, not already dispatched work.
   *
   * @returns DeploymentStagingReceipt The guarded cron operation and durable activation status.
   * @throws ApiError
   */
  public static applyDeploymentCronStaging({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: DeploymentCronStagingRequest,
  }): CancelablePromise<DeploymentStagingReceipt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployment-cron-staging',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        402: `The replacement exceeds the app or account cron quota, or the plan does not allow crons.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `deployment_cron_conflict; app, deployment, HTTP cron set, revision or ownership changed.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Cron staging storage is unavailable; scheduling recovery remains pending.`,
      },
    });
  }
  /**
   * Read the deployment policy revision and current profiling and tracing.
   * Atomically snapshots the owned app's policy group and latest deployment
   * identity. Use this snapshot to prepare a private pre-submission journal.
   * This endpoint does not change configuration or enqueue builds.
   *
   * @returns DeploymentStagingSnapshot The current policy snapshot.
   * @throws ApiError
   */
  public static getDeploymentStagingSnapshot({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<DeploymentStagingSnapshot> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployment-staging',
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
   * Atomically stage or recover profiling and tracing for one deploy attempt.
   * Requires the same write scope and MFA checks as app settings PATCH.
   * Only profiling and tracing are supported. The exact app, unchanged latest
   * deployment and policy revision protect staging. An ownership token and
   * canonical intent digest protect cleanup against concurrent edits and ABA
   * changes. Cleanup before a delayed stage fences that stage out. No builds
   * are created. The endpoint uses its own revision protocol rather than the
   * HTTP response replay cache. A conflict leaves cleanup pending; there is
   * no unchecked fallback. Accepted or uncertain deployment submission must
   * preserve staged policies rather than requesting cleanup.
   *
   * @returns DeploymentStagingReceipt The policies were staged or their cleanup completed.
   * @throws ApiError
   */
  public static applyDeploymentStaging({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: DeploymentStagingRequest,
  }): CancelablePromise<DeploymentStagingReceipt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployment-staging',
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
        409: `deployment_staging_conflict; app, deployment, policy revision or ownership changed.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Staging storage is unavailable; the journal remains pending.`,
      },
    });
  }
  /**
   * Read the immutable acceptance receipt for a service-abort attempt.
   * Requires deployment-read access to the owned app. Returns immutable acceptance
   * of an exact reviewed default or named-environment service abort, including the original native
   * reverse-handoff request ID, even after the current handoff changes. Acceptance
   * does not establish gateway acknowledgement, request draining, completion or
   * current health. Compare the request ID separately with the observed handoff.
   * A 404 means no retained evidence; it never proves rejection or permits replay.
   * The receipt is retained with the candidate deployment audit and app. Named receipts
   * also require the original project/environment UUIDs to match the current app
   * and environment. Deleted, replaced or moved targets return no evidence.
   *
   * @returns ServiceAbortReceipt The immutable receipt for the original reviewed service abort.
   * @throws ApiError
   */
  public static getServiceAbortReceipt({
    slug,
    attemptId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The opaque attempt ID persisted before reviewed service abort.
     */
    attemptId: string,
  }): CancelablePromise<ServiceAbortReceipt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/service-aborts/{attempt_id}',
      path: {
        'slug': slug,
        'attempt_id': attemptId,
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
        503: `Service-abort receipt storage is unavailable.`,
      },
    });
  }
  /**
   * Read the acceptance receipt for a promotion attempt.
   * Requires deployment-read access to the owned app. Returns the original
   * candidate and original serving guard even after traffic changes. A 404 means no retained
   * receipt is available; it does not establish that the request was rejected and must never
   * trigger automatic resubmission. Receipts expire when their deployment
   * or app is purged. Named environment identities must still exist. This lookup never changes traffic.
   *
   * @returns DeploymentPromotionReceipt The immutable receipt for the original guarded traffic promotion.
   * @throws ApiError
   */
  public static getDeploymentPromotionReceipt({
    slug,
    attemptId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The opaque attempt ID persisted before guarded traffic promotion.
     */
    attemptId: string,
  }): CancelablePromise<DeploymentPromotionReceipt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployment-promotions/{attempt_id}',
      path: {
        'slug': slug,
        'attempt_id': attemptId,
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
        503: `Promotion receipt storage is unavailable.`,
      },
    });
  }
  /**
   * Read the saved hosted repair submission.
   * @returns PromotionRepairSubmission The retained review or draft receipt.
   * @throws ApiError
   */
  public static getPromotionRepairSubmission({
    slug,
    attemptId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Promotion attempt whose repair submission should be read or reviewed.
     */
    attemptId: string,
  }): CancelablePromise<PromotionRepairSubmission> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission',
      path: {
        'slug': slug,
        'attempt_id': attemptId,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Save a repair draft review from a verified hosted patch or an already-pushed repair commit.
   * @returns PromotionRepairSubmission The saved repair draft review for the submitted file changes.
   * @throws ApiError
   */
  public static savePromotionRepairSubmission({
    slug,
    attemptId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Promotion attempt whose repair submission should be read or reviewed.
     */
    attemptId: string,
    requestBody: RepairSubmissionReport,
  }): CancelablePromise<PromotionRepairSubmission> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission',
      path: {
        'slug': slug,
        'attempt_id': attemptId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Propose or validate a FastAPI repair in a hosted sandbox.
   * @returns PromotionRepairPatchRun A durable repair validation run that can be reopened by ID.
   * @throws ApiError
   */
  public static startPromotionRepairPatch({
    slug,
    attemptId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Promotion attempt the proposed patch will repair.
     */
    attemptId: string,
    requestBody: PromotionRepairPatchRequest,
  }): CancelablePromise<PromotionRepairPatchRun> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/patch-runs',
      path: {
        'slug': slug,
        'attempt_id': attemptId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Revalidate an unpublished GitHub repair on the current production base.
   * @returns PromotionRepairPatchRun The saved validation run for the selected production base.
   * @throws ApiError
   */
  public static revalidatePromotionRepairPatch({
    slug,
    attemptId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Promotion attempt whose reviewed patch should be revalidated.
     */
    attemptId: string,
  }): CancelablePromise<PromotionRepairPatchRun> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/patch-runs/revalidate',
      path: {
        'slug': slug,
        'attempt_id': attemptId,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Read the recorded patch validation status and exact tested Git tree.
   * @returns PromotionRepairPatchRun The retained validation run.
   * @throws ApiError
   */
  public static getPromotionRepairPatch({
    slug,
    attemptId,
    runId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Promotion attempt that owns the validation run.
     */
    attemptId: string,
    /**
     * ID of the specific repair patch validation run.
     */
    runId: string,
  }): CancelablePromise<PromotionRepairPatchRun> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/patch-runs/{run_id}',
      path: {
        'slug': slug,
        'attempt_id': attemptId,
        'run_id': runId,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Publish the exact approved repair review as a GitHub draft.
   * Agent writes use the existing approval gate. GitHub requires pull request write access and, for managed branches, contents write access.
   * @returns PromotionRepairSubmission The draft publication receipt or the saved review while publication is pending.
   * @throws ApiError
   */
  public static applyPromotionRepairSubmission({
    slug,
    attemptId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Promotion attempt whose approved repair draft should be published.
     */
    attemptId: string,
    requestBody: RepairSubmissionApply,
  }): CancelablePromise<PromotionRepairSubmission> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/apply',
      path: {
        'slug': slug,
        'attempt_id': attemptId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Resume an approved hosted repair draft.
   * Continues a started, approved publication for a managed branch. For a pushed branch, reconciles a draft GitHub has already created.
   * @returns PromotionRepairSubmission The recoverable repair review and any draft receipt already recorded.
   * @throws ApiError
   */
  public static recoverPromotionRepairSubmission({
    slug,
    attemptId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Promotion attempt whose draft submission should be recovered.
     */
    attemptId: string,
    requestBody: RepairSubmissionApply,
  }): CancelablePromise<PromotionRepairSubmission> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/recover',
      path: {
        'slug': slug,
        'attempt_id': attemptId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Read the reviewed draft registered for a failed production promotion.
   * @returns RegressionIncidentRepair The saved draft, pinned repository, commits and tested Git tree.
   * @throws ApiError
   */
  public static getPromotionRepairDraft({
    slug,
    attemptId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Original failed default production promotion.
     */
    attemptId: string,
  }): CancelablePromise<RegressionIncidentRepair> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployment-promotions/{attempt_id}/repair',
      path: {
        'slug': slug,
        'attempt_id': attemptId,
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
   * Register the reviewed GitHub draft for a failed production promotion.
   * Requires deploy access. GitHub must confirm the open draft, pinned repository, reviewed production base and fix commit. Repeat the same request to recover a lost registration response.
   * @returns RegressionIncidentRepair The saved draft registration.
   * @throws ApiError
   */
  public static registerPromotionRepairDraft({
    slug,
    attemptId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Original failed default production promotion.
     */
    attemptId: string,
    requestBody: RegressionRepairRegistration,
  }): CancelablePromise<RegressionIncidentRepair> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/deployment-promotions/{attempt_id}/repair',
      path: {
        'slug': slug,
        'attempt_id': attemptId,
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
   * Verify the release serving on the canonical production URL.
   * Requires deploy access. Resumes one accepted promotion without changing traffic.
   * Probes a public HTTP route of the app's default production scope and retains
   * attributed results. Set predecessor to observe the prior release after a
   * guarded rollback. The check can wake the serving release.
   *
   * @returns PromotionServingVerification The serving observation for the selected promotion target.
   * @throws ApiError
   */
  public static verifyDeploymentPromotion({
    slug,
    attemptId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Promotion attempt to verify on the canonical production route.
     */
    attemptId: string,
    requestBody: PromotionServingVerificationRequest,
  }): CancelablePromise<PromotionServingVerification> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployment-promotions/{attempt_id}/verify',
      path: {
        'slug': slug,
        'attempt_id': attemptId,
      },
      body: requestBody,
      mediaType: 'application/json',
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
        503: `Storage for the exact promotion verification receipt is unavailable.`,
      },
    });
  }
  /**
   * Replay one recorded GET on a retained release in a private sandbox.
   * Requires deploy access and verified email. Reuses a replay ID for the same deployment and fixture. A replay makes an isolated observation and carries no production traffic authority.
   * @returns ProductionReplay Existing replay receipt.
   * @throws ApiError
   */
  public static startProductionReplay({
    slug,
    attemptId,
    run,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Promotion attempt that owns the replay run.
     */
    attemptId: string,
    /**
     * ID of the retained production replay run.
     */
    run: string,
    requestBody: ProductionReplayRequest,
  }): CancelablePromise<ProductionReplay> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/deployment-promotions/{attempt_id}/replays/{run}',
      path: {
        'slug': slug,
        'attempt_id': attemptId,
        'run': run,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The gap, retained artifact or replay ID did not match.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `The replay service is unavailable.`,
      },
    });
  }
  /**
   * Read the outcome of an isolated production route replay.
   * @returns ProductionReplay The pending replay, attributed result, or blocker.
   * @throws ApiError
   */
  public static getProductionReplay({
    slug,
    attemptId,
    run,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Promotion attempt that owns the replay run.
     */
    attemptId: string,
    /**
     * ID of the retained production replay run.
     */
    run: string,
  }): CancelablePromise<ProductionReplay> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployment-promotions/{attempt_id}/replays/{run}',
      path: {
        'slug': slug,
        'attempt_id': attemptId,
        'run': run,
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
        503: `Replay receipt storage is unavailable.`,
      },
    });
  }
  /**
   * Compare the same GET on the last passing and suspect retained releases.
   * Requires deploy access and verified email. Reserves both private sandboxes with the same fixture. Reuses a comparison ID with the original pair and fixture.
   * @returns ProductionReplayComparison Existing comparison receipt.
   * @throws ApiError
   */
  public static startProductionReplayComparison({
    slug,
    attemptId,
    comparison,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Promotion attempt that owns the replay comparison.
     */
    attemptId: string,
    /**
     * ID of the comparison to read under this promotion attempt.
     */
    comparison: string,
    requestBody: ProductionReplayComparisonRequest,
  }): CancelablePromise<ProductionReplayComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/deployment-promotions/{attempt_id}/replay-comparisons/{comparison}',
      path: {
        'slug': slug,
        'attempt_id': attemptId,
        'comparison': comparison,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The release pair, comparison ID or retained deployment did not match.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `The comparison service is unavailable.`,
      },
    });
  }
  /**
   * Read both receipts for an isolated production GET comparison.
   * @returns ProductionReplayComparison Comparison receipt containing observations and per-release blockers.
   * @throws ApiError
   */
  public static getProductionReplayComparison({
    slug,
    attemptId,
    comparison,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Promotion attempt that owns the replay comparison.
     */
    attemptId: string,
    /**
     * ID of the comparison to read under this promotion attempt.
     */
    comparison: string,
  }): CancelablePromise<ProductionReplayComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployment-promotions/{attempt_id}/replay-comparisons/{comparison}',
      path: {
        'slug': slug,
        'attempt_id': attemptId,
        'comparison': comparison,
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
        503: `Comparison receipt storage is unavailable.`,
      },
    });
  }
  /**
   * Resolve an isolated replay comparison to the candidate's exact repair source.
   * Returns a source handoff for an isolated replay with a passing baseline and a failing candidate. The handoff supports local GET repair.
   * @returns ProductionReplayRepair Exact repair source and comparison receipt.
   * @throws ApiError
   */
  public static getProductionReplayRepair({
    slug,
    comparison,
    includeFixture,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * ID of the replay comparison to use for repair review.
     */
    comparison: string,
    /**
     * Include the retained synthetic fixture for a local check.
     */
    includeFixture?: boolean,
  }): CancelablePromise<ProductionReplayRepair> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/replay-comparisons/{comparison}/repair',
      path: {
        'slug': slug,
        'comparison': comparison,
      },
      query: {
        'include_fixture': includeFixture,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The comparison, pinned fixture, or candidate source is unavailable for repair.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Comparison receipt or source storage is unavailable.`,
      },
    });
  }
  /**
   * Recover a reviewed production comparison draft and its exact preview verification.
   * @returns ProductionReplayDraft Current draft and preview status.
   * @throws ApiError
   */
  public static getProductionReplayDraft({
    slug,
    comparison,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * ID of the comparison the GitHub draft should track.
     */
    comparison: string,
  }): CancelablePromise<ProductionReplayDraft> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/replay-comparisons/{comparison}/draft',
      path: {
        'slug': slug,
        'comparison': comparison,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The comparison or reviewed draft has changed or is unavailable.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Draft tracking or verification is unavailable.`,
      },
    });
  }
  /**
   * Save the approved comparison repair plan before creating its GitHub draft.
   * An identical plan may be submitted again. The plan pins the reviewed base, fix commit, tested Git tree, and fixture digest.
   * @returns void
   * @throws ApiError
   */
  public static prepareProductionReplayDraft({
    slug,
    comparison,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * ID of the comparison the GitHub draft should track.
     */
    comparison: string,
    requestBody: ProductionReplayDraftPlan,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/replay-comparisons/{comparison}/draft',
      path: {
        'slug': slug,
        'comparison': comparison,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The stored comparison or draft source changed during this update.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `The service could not save the selected comparison draft.`,
      },
    });
  }
  /**
   * Check the current exact private preview artifact using the saved comparison fixture.
   * @returns ProductionReplayDraft The exact preview's current verification receipt.
   * @throws ApiError
   */
  public static verifyProductionReplayDraft({
    slug,
    comparison,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * ID of the replay comparison whose draft should be verified.
     */
    comparison: string,
    requestBody: ProductionReplayDraftCheck,
  }): CancelablePromise<ProductionReplayDraft> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/replay-comparisons/{comparison}/draft/verification',
      path: {
        'slug': slug,
        'comparison': comparison,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The selected draft or comparison no longer matches the verification request.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `The service could not run the saved draft’s preview check.`,
      },
    });
  }
  /**
   * Read the immutable acceptance receipt for a deployment attempt.
   * Requires deployment-read access to the owned app. Returns the original
   * deployment even after failure or supersession. A 404 means no retained
   * receipt is available; it does not establish rejection and must never
   * trigger automatic resubmission. Receipts expire when their deployment
   * or app is purged. This lookup does not enqueue builds or change traffic.
   *
   * @returns DeploymentSubmissionReceipt The immutable accepted submission receipt.
   * @throws ApiError
   */
  public static getDeploymentSubmission({
    slug,
    attemptId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The opaque attempt ID persisted before deployment submission.
     */
    attemptId: string,
  }): CancelablePromise<DeploymentSubmissionReceipt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployment-submissions/{attempt_id}',
      path: {
        'slug': slug,
        'attempt_id': attemptId,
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
        503: `Receipt storage is unavailable.`,
      },
    });
  }
  /**
   * List deployments for an app.
   * Newest first for the app identified by `slug`, ordered by creation
   * time and then deployment ID, both descending. Pass `next_cursor` as
   * `before` to include ties. A legacy timestamp excludes the entire
   * timestamp from the next page. Unknown or
   * cross-account app slugs return the same IDOR-safe 404 surface as the
   * other app-scoped endpoints.
   * Cleared deployments are omitted; their audit records are kept.
   * Filters combine with AND before pagination. Specify each at most
   * once and repeat the same selection with every snapshot. Status is
   * evaluated on each read. Time bounds are inclusive and since must
   * be at or before until. Time-filtered results preserve fractional
   * seconds in created_at.
   *
   * @returns DeploymentListResponse A paginated list of deployments for the app.
   * @throws ApiError
   */
  public static listAppDeployments({
    slug,
    limit = 50,
    commitSha,
    status,
    environment,
    since,
    until,
    before,
    snapshot,
    includeProductionGraph,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Page size for this app (1–200; default 50).
     */
    limit?: number,
    /**
     * Match one full lowercase Git SHA before applying the page limit. Repeat the same value with each snapshot continuation.
     */
    commitSha?: string,
    /**
     * Current deployment status.
     */
    status?: 'pending' | 'building' | 'imaging' | 'snapshotting' | 'live' | 'failed' | 'superseded' | 'cancelled' | 'built',
    /**
     * Exact deployment scope. The legacy default scope and named production environment are distinct.
     */
    environment?: string,
    /**
     * Created at or after this RFC3339 timestamp with up to nine fractional digits.
     */
    since?: string,
    /**
     * Created at or before this RFC3339 timestamp with up to nine fractional digits.
     */
    until?: string,
    /**
     * Opaque next_cursor or a legacy RFC3339Nano timestamp.
     */
    before?: string,
    /**
     * Send start to exclude later inserts, then echo the returned snapshot on this endpoint with each next_cursor.
     */
    snapshot?: string,
    /**
     * Include the app's deployment from the active Production release graph on the first page, when one exists.
     */
    includeProductionGraph?: boolean,
  }): CancelablePromise<DeploymentListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployments',
      path: {
        'slug': slug,
      },
      query: {
        'limit': limit,
        'commit_sha': commitSha,
        'status': status,
        'environment': environment,
        'since': since,
        'until': until,
        'before': before,
        'snapshot': snapshot,
        'include_production_graph': includeProductionGraph,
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
   * Create a deployment.
   * Two content-types are accepted:
   * - `application/json` (`CreateDeploymentRequest` with an `image` field): prebuilt OCI reference.
   * - `multipart/form-data`: source tarball upload (or Dockerfile escape hatch).
   * Source size is plan-capped (Free/Hobby 100 MB, Pro/Scale 250 MB).
   * The optional `workflows` array is plan-gated and schema-validated;
   * accepted definitions are persisted with the deployment and snapshotted
   * when a workflow run starts.
   *
   * @returns DeploymentResponse The deployment whose build has been accepted and queued.
   * @throws ApiError
   */
  public static createDeployment({
    slug,
    requestBody,
    idempotencyKey,
    deploymentAttemptId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Either a prebuilt OCI image reference (`application/json`) or a source tarball upload (`multipart/form-data`). See the operation description for plan size caps.
     */
    requestBody: CreateDeploymentRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
    /**
     * Persist a random opaque ID before submission to recover lost acceptance
     * replies. The accepted attempt remains bound to its original deployment,
     * including after failure or supersession. Missing receipts never authorize
     * resubmission. Independent from Idempotency-Key replay.
     * Concurrent accepted/in-progress attempts may return 409 with
     * deployment_attempt_accepted or deployment_attempt_pending; recover
     * acceptance using the receipt instead of treating that conflict as rejection.
     *
     */
    deploymentAttemptId?: string,
  }): CancelablePromise<DeploymentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployments',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
        'Deployment-Attempt-ID': deploymentAttemptId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: image_egress_denied — registry is in RFC1918 / IMDS / link-local, or blocked egress range; or email_verification_required when the account email is unverified.`,
        409: `code: application_standards_pending. Inherited application controls must be persisted before this service accepts a deployment. Retry after enrollment completes.`,
        413: `code: source_too_large`,
        422: `code: deploy_failed | image_not_found | image_manifest_invalid | build_oom | build_timeout | stateless_only_violation`,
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
   * The layers of the app's latest uploaded local image.
   * Requires deploy:write or admin. Lists the manifest digest and layers of
   * the last OCI image archive committed for this app, so a redeploy can
   * upload only the layers it lacks with reuse_image_base. Only the
   * latest image is kept. Unavailable while local image deploys are off
   * for the account.
   *
   * @returns ImageBase The app's image base.
   * @throws ApiError
   */
  public static getAppImageBase({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ImageBase> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/image-base',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: image_egress_denied — registry is in RFC1918 / IMDS / link-local, or blocked egress range; or email_verification_required when the account email is unverified.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Deploy an immutable image after CI publishes it.
   * Requires deploy:write or admin and the normal deployment authentication
   * checks. App-bound deploy tokens and CI bearer tokens are accepted.
   * The app must be a project workload configured with image:. The required
   * image is a full registry/repository@sha256:digest reference matching that
   * workload's declared registry and repository. A digest-pinned declaration
   * accepts only its declared digest. Tags are rejected; send the digest
   * returned by the build/push step after publication completes.
   *
   * For image workloads in an active production project release,
   * the active member's digest returns that existing deployment without
   * changing it. Other digests must use an atomic project release.
   *
   * App, normalized deployment scope, and image reference form a durable
   * delivery identity. First delivery creates one pending OCI deployment
   * without a source build. Repeated deliveries return the original row and
   * its current status, including terminal states, without creating a new
   * deployment. The first accepted configuration wins for this identity;
   * use ordinary deployment or retry endpoints for intentional redeploys.
   * Changing scope creates an independent delivery.
   *
   * Normal signature, security, plan, traffic, and account deploy-rate
   * admission apply. The Compose main container port defaults the port
   * override. Omitted workflows and the source release command inherit from
   * the latest image deployment in the same scope. Image commands, service
   * bindings, and scoped environment settings use the existing app contract.
   * Optional overrides and rollout policies follow CreateDeploymentRequest.
   * The project image declaration is retained. This is a CI handoff endpoint;
   * native registry webhook payloads and registry polling are not supported.
   *
   * @returns DeploymentResponse The original deployment for an accepted delivery or active project image.
   * @throws ApiError
   */
  public static publishAppImage({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateDeploymentRequest,
  }): CancelablePromise<DeploymentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/image-published',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: image_egress_denied — registry is in RFC1918 / IMDS / link-local, or blocked egress range; or email_verification_required when the account email is unverified.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: deploy_failed | image_not_found | image_manifest_invalid | build_oom | build_timeout | stateless_only_violation`,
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
   * Compare measured compute and request outcomes around a production rollout.
   * Compares a settled 15-minute window before the rollout started with
   * a 15-minute window after the release took full production traffic.
   * Requires observed traffic from one release per window, similar HTTP
   * traffic and complete request and metering coverage. The comparison
   * is advisory and returns an explicit status when evidence is unavailable.
   *
   * @returns ReleaseEfficiencyResponse Window boundaries and the status of the comparison.
   * @throws ApiError
   */
  public static getReleaseEfficiency({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Deployment whose rollout is compared.
     */
    id: string,
  }): CancelablePromise<ReleaseEfficiencyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployments/{id}/efficiency',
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
   * Fetch a deployment release summary and diff.
   * Returns the selected deployment, its immediately preceding release,
   * a stable field-level diff of non-secret release metadata, and the
   * deployment id the app rollback operation would currently target.
   * Unknown, cross-account, or slug/deployment-mismatch requests return
   * the same IDOR-safe 404 surface as the other app-scoped reads.
   *
   * @returns DeploymentSummaryResponse The release summary.
   * @throws ApiError
   */
  public static getAppDeploymentSummary({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<DeploymentSummaryResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployments/{id}/summary',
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
   * Fetch the latest deployment for an app.
   * Returns the app's newest deployment by `created_at DESC`. The app slug
   * and deployment are resolved within the authenticated account; an
   * unknown or cross-account app and a never-deployed app all return the
   * same IDOR-safe 404 surface.
   *
   * @returns DeploymentResponse The latest deployment.
   * @throws ApiError
   */
  public static getLatestAppDeployment({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<DeploymentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployments/latest',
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
   * Create a developer deployment from a complete source snapshot or delta.
   * Transport used only for ad-hoc developer environments created by
   * `gregale dev`. With an empty `dev_source_base`, `source` is a complete
   * source archive. With a base revision, `source` contains changed entries
   * and `dev_source_deleted` removes paths from the cached base.
   *
   * The cache is account/app scoped, node-local, and disposable. The API
   * reconstructs and verifies a complete archive before applying the same
   * source-root, stateful-shape, secret-scan, Dockerfile, function, and
   * enqueue gates as an ordinary source deployment. A missing base returns
   * 409 `dev_source_base_missing`; clients retry the target as a complete
   * snapshot. Older servers safely return 404 on this distinct route.
   *
   * @returns DeploymentResponse The reconstructed developer deployment whose build has been accepted and queued.
   * @throws ApiError
   */
  public static deployDevSource({
    slug,
    formData,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    formData: {
      /**
       * Complete tar.gz when dev_source_base is absent; otherwise a tar.gz of changed entries.
       */
      source: Blob;
      /**
       * Canonical cached source revision. Omit for a complete snapshot.
       */
      dev_source_base?: string;
      /**
       * Canonical revision of the complete source tree after reconstruction.
       */
      dev_source_target: string;
      /**
       * JSON string array of canonical archive paths removed since dev_source_base.
       */
      dev_source_deleted?: string;
      /**
       * Set to true to build this sync at once even when it reaches the running instance as a live patch. Without it, such a sync's build waits until the developer stops saving and a later sync replaces it.
       */
      dev_source_build_now?: string;
      dockerfile?: boolean;
      runtime?: 'node22' | 'python312' | 'go124' | 'go124-alpine' | 'node24' | 'python313' | 'binary';
      handler?: string;
      /**
       * Startup readiness for this developer-source deployment, encoded as JSON with one HTTP path or standard gRPC health selector.
       */
      healthcheck?: string;
      /**
       * Build directory within the developer-source archive. Empty or omitted inherits the app's configured root; '.' selects the archive root.
       */
      source_root?: string;
      /**
       * Named environment scope read by the deployment; omitted uses default.
       */
      scope?: string;
      /**
       * Optional JSON workflow-definition array attached to this developer deployment.
       */
      workflows?: string;
    },
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<DeploymentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployments/dev-source',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      formData: formData,
      mediaType: 'multipart/form-data',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: email_verification_required — verify the account email before deploying code or changing billing settings.`,
        404: `code: not_found`,
        409: `code: dev_source_base_missing | application_standards_pending. A missing source base requires a complete snapshot; pending inherited controls require enrollment to finish.`,
        413: `code: source_too_large`,
        422: `code: deploy_failed | image_not_found | image_manifest_invalid | build_oom | build_timeout | stateless_only_violation`,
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
   * Create a deployment from a Git source-ref (headless).
   * Headless deploy path.
   * Resolves the GitHub install bound to the caller's account,
   * fetches the (repo, ref) tarball via the GitHub bridge, spools
   * it under the per-plan SourceTarballMaxMB cap, validates shape,
   * and enqueues a build (Kind=DeploymentKindGitHub) pinned to
   * the resolved 40-char commit SHA.
   *
   * Designed for CI runners: bearer token only, no GitHub env
   * vars required. Idempotency-Key collapses concurrent / retried
   * CI jobs into one build row.
   *
   * Distinct from the dashboard bind path (`POST
   * /v1/apps/{slug}/deployments` with a `source` multipart
   * upload) which goes through the browser + UI bind picker.
   *
   * @returns DeploymentResponse The source-ref deployment whose build has been accepted and queued.
   * @throws ApiError
   */
  public static createDeploymentFromSourceRef({
    slug,
    requestBody,
    idempotencyKey,
    deploymentAttemptId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SourceRefDeployRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
    /**
     * Persist a random opaque ID before submission to recover lost acceptance
     * replies. The accepted attempt remains bound to its original deployment,
     * including after failure or supersession. Missing receipts never authorize
     * resubmission. Independent from Idempotency-Key replay.
     * Concurrent accepted/in-progress attempts may return 409 with
     * deployment_attempt_accepted or deployment_attempt_pending; recover
     * acceptance using the receipt instead of treating that conflict as rejection.
     *
     */
    deploymentAttemptId?: string,
  }): CancelablePromise<DeploymentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployments/source-ref',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
        'Deployment-Attempt-ID': deploymentAttemptId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: invalid_ref | validation_failed. ref must be a valid 40-char
        SHA, branch, or tag. source_branch can only be paired with a full
        commit SHA.
        `,
        401: `code: unauthorized`,
        403: `code: email_verification_required — verify the account email before deploying code or changing billing settings.`,
        404: `No durable GitHub install bound to the caller's account
        (code: github_install_not_found).
        `,
        409: `code: source_ref_stale. source_branch no longer points at the
        requested immutable commit SHA. A service awaiting inherited
        controls instead returns code: application_standards_pending.
        `,
        413: `code: source_too_large`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `The GitHub integration unreachable or source-ref tarball fetch failed
        (code: source_ref_unavailable). Retry in ~30s. A PR preview whose
        managed PostgreSQL database is still provisioning answers
        code: preview_database_provisioning; retry after Retry-After.
        `,
      },
    });
  }
  /**
   * @deprecated
   * Create a deployment from a CLI-uploaded local tarball (zero-config).
   * Zero-config deploy path.
   * This multipart endpoint is deprecated for new clients. Use the
   * resumable upload session endpoints under `/v1/uploads` for progress,
   * retry-safe chunking, and commit deduplication; this route remains
   * available during the migration window.
   * The CLI uploads a gzipped tar via the `tarball` form field and
   * an optional informational `{repo, ref}` JSON sidecar. The CLI
   * binary is the trust root: The API does NOT consult
   * `github_installations` and does NOT attempt a server-side git
   * fetch.
   *
   * Distinct from the source-ref path
   * (`POST /v1/apps/{slug}/deployments/source-ref`) which
   * resolves the GitHub install and pins the tarball to a 40-char
   * SHA. The source-ref handler is unchanged; this is a parallel
   * trust path for first-deploy customers without the GitHub App
   * installed.
   *
   * Wire shape:
   * multipart/form-data with two fields:
   * - `tarball` (required): the gzipped tar, capped at the
   * per-plan `SourceTarballMaxMB`.
   * - `sidecar` (optional): JSON `{repo, ref}` recorded on
   * the build row for provenance only. The build pipeline
   * does NOT use the sidecar to fetch upstream — the tarball
   * bytes are the build source, and the sidecar is purely
   * informational. Operators relying on source-pinning MUST
   * use the source-ref path instead.
   *
   * Lifecycle (fix): the refactored zero-config
   * CLI path runs `POST /v1/apps` (CreateApp) BEFORE this endpoint,
   * so a brand-new slug gets a 201 from CreateApp and a 202 from
   * this endpoint. A direct hit on this endpoint with a slug that
   * has never been created returns 404 — pre-#1182 zero-config
   * customers hit this with "no such app"; the fix folds the
   * path through CreateApp so the slug always exists by the time
   * this endpoint is reached.
   *
   * Audit kind: `deploy.local_tarball` (distinct from
   * `deploy.source_ref`).
   *
   * Every response carries the RFC 9745 `Deprecation` date,
   * RFC 8594 `Sunset` date, and RFC 8288 `Link` relations. Clients
   * should migrate to `POST /v1/uploads` before the sunset date.
   *
   * @returns DeploymentResponse The local-tarball deployment whose build has been accepted and queued.
   * @throws ApiError
   */
  public static createDeploymentFromSourceTarball({
    slug,
    formData,
    idempotencyKey,
    deploymentAttemptId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    formData: {
      tarball: Blob;
      sidecar?: SourceTarballDeployRequest;
    },
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
    /**
     * Persist a random opaque ID before submission to recover lost acceptance
     * replies. The accepted attempt remains bound to its original deployment,
     * including after failure or supersession. Missing receipts never authorize
     * resubmission. Independent from Idempotency-Key replay.
     * Concurrent accepted/in-progress attempts may return 409 with
     * deployment_attempt_accepted or deployment_attempt_pending; recover
     * acceptance using the receipt instead of treating that conflict as rejection.
     *
     */
    deploymentAttemptId?: string,
  }): CancelablePromise<DeploymentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployments/source-tarball',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
        'Deployment-Attempt-ID': deploymentAttemptId,
      },
      formData: formData,
      mediaType: 'multipart/form-data',
      errors: {
        400: `code: validation_failed. Missing \`tarball\` field, malformed
        sidecar JSON, or invalid tarball shape.
        `,
        401: `code: unauthorized`,
        403: `code: email_verification_required — verify the account email before deploying code or changing billing settings.`,
        404: `code: not_found. The slug does not exist OR belongs to
        another account (loadAppAndPreflight's IDOR silent-404 —
        the API deliberately returns the same shape for both cases
        to avoid leaking the existence of other customers'
        apps). The refactored zero-config CLI path
        runs CreateApp before this endpoint, so a slug should
        always exist by the time the request lands here; a 404
        on the CLI path is the symptom of a misconfigured
        --name pointing at a row the caller doesn't own.
        `,
        409: `code: application_standards_pending. Inherited application controls must be persisted before this service accepts a deployment. Retry after enrollment completes.`,
        413: `code: source_too_large`,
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
   * Read a coherent worker-generation residency snapshot
   * @returns WorkerRolloutObservation Database snapshot of selected and retired worker residents. Does not establish queue processing or external consumer completion.
   * @returns Problem Generic 503 envelope. Used by the API capacity gate (e.g.
   * host age recipient not loaded → registry credential PUT
   * returns 503 instead of accepting plaintext).
   *
   * @throws ApiError
   */
  public static getWorkerRolloutObservation({
    slug,
    id,
    environment,
    scope,
  }: {
    /**
     * Application slug for worker rollout observation.
     */
    slug: string,
    /**
     * Exact deployment ID for worker rollout observation.
     */
    id: string,
    /**
     * Selected environment for passive worker generation observations; omit for the default scope.
     */
    environment?: string,
    /**
     * Explicit default scope. Exactly one selector is required.
     */
    scope?: 'default',
  }): CancelablePromise<WorkerRolloutObservation | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/rollouts/{id}/observation',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'environment': environment,
        'scope': scope,
      },
    });
  }
  /**
   * Roll back to the previous deployment, or to a specific historical deployment.
   * Without a request body, rolls back to the most-recent superseded
   * deployment (the pre-#976 behaviour).
   *
   * With `target_deployment_id` in the body, rolls back to the
   * named deployment. The id must belong to this app and the row
   * must be superseded or live with zero traffic. Rolling back to the
   * already-current live deployment is rejected (409
   * `rollback_target_already_live`). A target whose snapshot has
   * been garbage-collected is rejected (409
   * `rollback_target_snapshot_expired`).
   * With both `target_deployment_id` and `expected_current_deployment_id`,
   * starts an exact checked rollback. The expected deployment must still
   * serve all traffic with no active rollout in this scope. A 202 response
   * includes `rollback_operation`, confirming durable intent. Readiness,
   * artifact and API contract checks precede a zero-traffic activation;
   * fresh binding evidence is checked at the traffic transaction. Service
   * completion also waits for the existing gateway ACK and drain handoff.
   * Stored binding enforcement requires this exact workflow.
   *
   * @returns DeploymentResponse The selected deployment and, for an exact checked request or service rollback, its accepted durable rollback operation. Acceptance does not imply completion.
   * @throws ApiError
   */
  public static rollbackApp({
    slug,
    idempotencyKey,
    rollbackAttemptId,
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
    /**
     * Persisted opaque identity for an exact default-scope request or service rollback without alert attribution, database restoration or release acknowledgement. The accepted operation UUID is this hexadecimal identity. Reuse returns 409 rollback_attempt_accepted or rollback_attempt_conflict without starting another operation; GET the original operation separately.
     */
    rollbackAttemptId?: string,
    requestBody?: RollbackRequest,
  }): CancelablePromise<DeploymentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/rollback',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
        'Rollback-Attempt-ID': rollbackAttemptId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: rollback_target_not_found — the named target_deployment_id does not match any deployment of this app (or does not exist).`,
        409: `code: no_rollback_target | rollback_target_already_live | rollback_target_snapshot_expired — rollback was rejected; see the response body for the specific code and detail.`,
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
   * List recent and protected production rollback targets.
   * Reports known blockers for up to 10 code rollback targets. Health is historical and a manual hold does not provide health evidence. The first page includes the most recently verified target when available, even if it is blocked.
   * @returns AppRollbackTargets Current release, previous revisions, health and protection.
   * @returns Problem The rollback target request failed.
   * @throws ApiError
   */
  public static listAppRollbackTargets({
    slug,
    beforeRevision,
    cursor,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * List candidates older than this revision. Use the cursor parameter for a stable continuation.
     */
    beforeRevision?: number,
    /**
     * Continue from next_cursor with the pinned target from the first page. Supply either cursor or before_revision.
     */
    cursor?: string,
  }): CancelablePromise<AppRollbackTargets | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/rollbacks/targets',
      path: {
        'slug': slug,
      },
      query: {
        'before_revision': beforeRevision,
        'cursor': cursor,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The deployment or its artifacts are unavailable or have changed.`,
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
   * Retain a production deployment and its signed cold-boot layers.
   * Extends a manual hold without shortening an existing one or changing traffic.
   * @returns AppRollbackProtection Protected release and retained layer bytes.
   * @returns Problem Rollback artifact protection could not be updated.
   * @throws ApiError
   */
  public static protectAppRollback({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: AppRollbackProtectionRequest,
  }): CancelablePromise<AppRollbackProtection | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/rollbacks/protect',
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
        409: `The selected target or its retained artifacts changed before protection could be saved.`,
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
   * Check an exact rollback pair before admission.
   * Reports known blockers for the current and target revisions. A successful check returns warnings, including any binding verification that requires a prepared target. Admission and routing recheck current conditions.
   * @returns BindingCheckFinding Preflight passed. Returns warnings, or an empty list when there are none.
   * @returns Problem A rollback preflight check failed.
   * @throws ApiError
   */
  public static preflightCheckedRollback({
    slug,
    expectedCurrentDeploymentId,
    targetDeploymentId,
    acknowledgeReleases = false,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The expected serving deployment ID or exact revision.
     */
    expectedCurrentDeploymentId: string,
    /**
     * The historical deployment ID or exact revision to restore.
     */
    targetDeploymentId: string,
    /**
     * Include the effect of proceeding across release commands.
     */
    acknowledgeReleases?: boolean,
  }): CancelablePromise<Array<BindingCheckFinding> | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/rollbacks/preflight',
      path: {
        'slug': slug,
      },
      query: {
        'expected_current_deployment_id': expectedCurrentDeploymentId,
        'target_deployment_id': targetDeploymentId,
        'acknowledge_releases': acknowledgeReleases,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `A deployment or release policy currently blocks the selected rollback pair.`,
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
   * Read an exact historical rollback operation.
   * Read-only progress for a pinned deployment pair. Complete includes a committed routing audit; service completion also requires the matching handoff to finish. Blocked operations retry fresh evidence without choosing another deployment.
   * @returns RollbackOperation Durable rollback progress.
   * @throws ApiError
   */
  public static getRollbackOperation({
    slug,
    operation,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the accepted historical rollback operation.
     */
    operation: string,
  }): CancelablePromise<RollbackOperation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/rollbacks/{operation}',
      path: {
        'slug': slug,
        'operation': operation,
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
   * Cancel a pending checked app rollback, including a partial traffic split.
   * Requires deploy access. Cancelling at 10% or 50% restores the previous deployment if the split is unchanged. The restoration field reports gateway acknowledgement. Repeated cancellation returns the original receipt. After cutover, use undo if eligible.
   * @returns RollbackOperation Terminal receipt with status failed and code rollback_cancelled.
   * @throws ApiError
   */
  public static cancelCheckedRollback({
    slug,
    operation,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The checked rollback operation UUID.
     */
    operation: string,
  }): CancelablePromise<RollbackOperation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/rollbacks/{operation}/cancel',
      path: {
        'slug': slug,
        'operation': operation,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `Routing already started or the operation cannot be cancelled.`,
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
   * Preview the reverse of a checked app rollback.
   * Read the exact deployment pair, artifact size, deadline and current blockers. A preview never reserves the undo or changes traffic.
   * @returns AppRollbackUndoPreview Inspect ready and any blocker before requesting an undo.
   * @throws ApiError
   */
  public static previewAppRollbackUndo({
    slug,
    operation,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The completed checked rollback operation UUID.
     */
    operation: string,
  }): CancelablePromise<AppRollbackUndoPreview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/rollbacks/{operation}/undo/preview',
      path: {
        'slug': slug,
        'operation': operation,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The reviewed routing audit, deployment pair or undo eligibility changed.`,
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
   * Undo a committed checked app rollback.
   * Requires deploy access. Accepts one reverse operation while the original rollback still serves all production traffic and the displaced release remains protected. Leaves databases unchanged.
   * @returns RollbackOperation Undo accepted. Poll the returned operation ID for routing and any requested health checks.
   * @throws ApiError
   */
  public static undoAppRollback({
    slug,
    operation,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the completed rollback to reverse.
     */
    operation: string,
    requestBody: AppRollbackUndoRequest,
  }): CancelablePromise<RollbackOperation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/rollbacks/{operation}/undo',
      path: {
        'slug': slug,
        'operation': operation,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The reviewed audit or serving deployment no longer matches, or the undo is no longer eligible.`,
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
   * Retry failed production health checks for a code rollback.
   * Requires deploy access. Reuses the original verification policy and GET paths. The restored deployment must still serve all production traffic. This operation never changes routing.
   * @returns Problem Verification could not be scheduled.
   * @returns RollbackOperation Verification scheduled. Poll the rollback operation for the new attempt.
   * @throws ApiError
   */
  public static recheckRollbackHealth({
    slug,
    operation,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the completed rollback whose failed health run will be retried.
     */
    operation: string,
    requestBody: RollbackHealthRecheckRequest,
  }): CancelablePromise<Problem | RollbackOperation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/rollbacks/{operation}/recheck',
      path: {
        'slug': slug,
        'operation': operation,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The latest attempt, serving deployment or verification paths changed.`,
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
   * Verify the restored release on the recorded regression route.
   * Requires deploy and debugger access. The incident must match the exact
   * completed rollback and identify a literal GET route of a public HTTP app.
   * Observes that route at the canonical production URL and attributes the
   * result to the restored release. The check can wake the restored release.
   *
   * @returns PromotionServingVerification The production serving observation after the rollback.
   * @throws ApiError
   */
  public static verifyRegressionRollback({
    slug,
    operation,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the completed rollback to verify against the recorded regression.
     */
    operation: string,
    requestBody: RegressionRollbackVerificationRequest,
  }): CancelablePromise<PromotionServingVerification> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/rollbacks/{operation}/verify',
      path: {
        'slug': slug,
        'operation': operation,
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
   * Attach an exact reviewed draft PR to a production regression incident.
   * Requires deploy and debugger access. GitHub must confirm the reviewed
   * repository, production base branch and commit, open draft, and exact
   * fix commit. Repeat the same registration to recover a lost response.
   *
   * @returns RegressionIncidentRepair The draft receipt recorded on the incident.
   * @throws ApiError
   */
  public static registerRegressionIncidentRepair({
    slug,
    id,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The regression incident ID from the webhook.
     */
    id: string,
    requestBody: RegressionRepairRegistration,
  }): CancelablePromise<RegressionIncidentRepair> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/regression-incidents/{id}/repair',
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
   * Preview a point-in-time restore and app switch.
   * Read the serving release, affected bindings, restore evidence and admission blockers. Needs apps:read and postgres:read. The preview leaves traffic and the database unchanged.
   * @returns DatabaseRestoreSwitchPreview The proposed restore switch or its current blocker.
   * @throws ApiError
   */
  public static previewDatabaseRestoreSwitch({
    slug,
    databaseId,
    name,
    pointInTime,
    scope,
    rehearsalRunId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the PostgreSQL database bound to the app and selected as the restore source.
     */
    databaseId: string,
    /**
     * New name for the restored copy.
     */
    name: string,
    /**
     * UTC recovery time to review for the proposed restore switch.
     */
    pointInTime: string,
    /**
     * Environment whose bindings would move. Omit for the default scope.
     */
    scope?: string,
    /**
     * Optional completed app recovery rehearsal to review for the same release, binding and restore point.
     */
    rehearsalRunId?: string,
  }): CancelablePromise<DatabaseRestoreSwitchPreview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/database-switches/restore-preview',
      path: {
        'slug': slug,
      },
      query: {
        'database_id': databaseId,
        'name': name,
        'point_in_time': pointInTime,
        'scope': scope,
        'rehearsal_run_id': rehearsalRunId,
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
   * Preview a managed database restore for an exact rollback pair.
   * Read-only check of the database, restore point, and release tasks the copy would roll back past. Starting the rollback rechecks conditions.
   * @returns RollbackDatabaseRestorePreview The proposed restore for the current pair.
   * @throws ApiError
   */
  public static previewRollbackDatabaseRestore({
    slug,
    expectedCurrentDeploymentId,
    targetDeploymentId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The deployment ID or revision expected to serve all traffic.
     */
    expectedCurrentDeploymentId: string,
    /**
     * The deployment ID or revision the rollback would restore.
     */
    targetDeploymentId: string,
  }): CancelablePromise<RollbackDatabaseRestorePreview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/database-switches/rollback-preview',
      path: {
        'slug': slug,
      },
      query: {
        'expected_current_deployment_id': expectedCurrentDeploymentId,
        'target_deployment_id': targetDeploymentId,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The serving pair changed or a rollback or restore condition blocks the preview.`,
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
   * List rollbacks that restore the database.
   * An app's database switches, newest first.
   * @returns DatabaseSwitchList The app's switches.
   * @throws ApiError
   */
  public static listDatabaseSwitches({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<DatabaseSwitchList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/database-switches',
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
   * Restore a database and move the app to the copy.
   * Restores one of the app's managed PostgreSQL databases to point_in_time as a new database and moves the app's bindings in the scope to it, keeping the live release. The app stops serving from fencing until it resumes on the copy. Writes after point_in_time stay only in the source database, which keeps every write. Needs the postgres:manage scope and a verified email. Follow the returned switch with GET; cancel it before it starts switching.
   * @returns DatabaseSwitch The switch was recorded and runs in the background.
   * @throws ApiError
   */
  public static createDatabaseSwitch({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateDatabaseSwitchRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<DatabaseSwitch> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/database-switches',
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * List native PostgreSQL migration switches.
   * Recorded migration activations for the app, newest first.
   * @returns MigrationDatabaseSwitchList The app's migration switches.
   * @throws ApiError
   */
  public static listMigrationDatabaseSwitches({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<MigrationDatabaseSwitchList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/database-switches/migration',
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
   * Activate a verified native PostgreSQL migration for one app environment
   * Starts a durable binding switch for a managed source and a single-zone native target. The operator keeps source writers paused through activation. Follow progress using the migration switch ID.
   * @returns MigrationDatabaseSwitch The migration activation is queued for the application environment.
   * @throws ApiError
   */
  public static activateManagedPostgresMigration({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: ActivateManagedPostgresMigrationRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<MigrationDatabaseSwitch> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/database-switches/migration',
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Read a native PostgreSQL migration switch.
   * Reports the activation phase, drain counts and outcome for a verified migration.
   * @returns MigrationDatabaseSwitch The recorded migration activation.
   * @throws ApiError
   */
  public static getMigrationDatabaseSwitch({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Migration activation UUID.
     */
    id: string,
  }): CancelablePromise<MigrationDatabaseSwitch> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/database-switches/migration/{id}',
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Cancel a native PostgreSQL migration switch.
   * The app keeps its current release and database. Once the bindings start switching, this operation returns database_switch_not_cancellable.
   * @returns MigrationDatabaseSwitch Cancellation recorded for the migration activation.
   * @throws ApiError
   */
  public static cancelMigrationDatabaseSwitch({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the migration activation to cancel.
     */
    id: string,
  }): CancelablePromise<MigrationDatabaseSwitch> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/database-switches/migration/{id}/cancel',
      path: {
        'slug': slug,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Read a managed PostgreSQL binding switch.
   * The switch's phase, databases, drain counts and outcome.
   * @returns DatabaseSwitch The switch.
   * @throws ApiError
   */
  public static getDatabaseSwitch({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Database switch UUID.
     */
    id: string,
  }): CancelablePromise<DatabaseSwitch> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/database-switches/{id}',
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Read a restore switch and its recorded application verification.
   * Reads the latest verification attempt and last pass for the switch. With max_age, also evaluates the recorded evidence using the control-plane clock. With require_current and max_age, also confirms the serving release and restored database binding. Requires app read access and postgres:read.
   * @returns PostgresRestoreSwitchStatus Current switch state, recorded verification receipts and optional freshness gate.
   * @throws ApiError
   */
  public static getPostgresRestoreSwitchStatus({
    slug,
    id,
    maxAge,
    requireCurrent,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Restore switch UUID.
     */
    id: string,
    /**
     * Positive probe age limit, such as 30m or 1d. Omit for receipt status alone.
     */
    maxAge?: string,
    /**
     * With max_age, require the verified environment, serving release and restored database binding to still match.
     */
    requireCurrent?: boolean,
  }): CancelablePromise<PostgresRestoreSwitchStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/database-switches/{id}/restore/verification',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'max_age': maxAge,
        'require_current': requireCurrent,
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
   * Verify a rehearsal-backed PostgreSQL restore switch.
   * Checks the serving release and restored binding before and after one owner-authorized GET using the rehearsal probe. Requires deploy access and postgres:read.
   * @returns PostgresRestoreSwitchVerification Switch phase and a separate application verification outcome.
   * @throws ApiError
   */
  public static verifyPostgresRestoreSwitch({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the completed restore switch whose application response should be verified.
     */
    id: string,
  }): CancelablePromise<PostgresRestoreSwitchVerification> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/database-switches/{id}/restore/verification',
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
   * Cancel a rollback that restores the database.
   * Unwinds the switch; the app keeps its current release and database. Refused with database_switch_not_cancellable once the switch started switching the release and the bindings.
   * @returns DatabaseSwitch Cancellation recorded; the worker unwinds the switch.
   * @throws ApiError
   */
  public static cancelDatabaseSwitch({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the database switch to cancel.
     */
    id: string,
  }): CancelablePromise<DatabaseSwitch> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/database-switches/{id}/cancel',
      path: {
        'slug': slug,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Recheck production health after a database rollback.
   * Requires deploy:write. Starts or returns the active recheck of a failed verification. Preserves the original switch result, database bindings and traffic.
   * @returns DatabaseSwitch The pending check and original switch receipt.
   * @throws ApiError
   */
  public static verifyDatabaseSwitch({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the failed database rollback to verify.
     */
    id: string,
  }): CancelablePromise<DatabaseSwitch> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/database-switches/{id}/verify',
      path: {
        'slug': slug,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Find the active production comparison rollout by app.
   * Returns the exact candidate and original GET evidence during the active rollout. Includes the last recorded production rollout outcome and current traffic when available, including while idle.
   * @returns ActiveProductionRollout Current production comparison rollout or idle status.
   * @throws ApiError
   */
  public static getActiveProductionRollout({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ActiveProductionRollout> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/rollouts/active',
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
   * List retained production comparison rollout outcomes.
   * Reads outcome evidence and any automatic investigation by promotion attempt. Reports current production traffic separately.
   * @returns ProductionRolloutHistory Rollout outcomes newest first, with an optional cursor for older attempts.
   * @throws ApiError
   */
  public static listProductionRolloutOutcomes({
    slug,
    status,
    attemptId,
    before,
    limit = 20,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Filter rollout history by a recorded outcome status.
     */
    status?: 'verified' | 'failed' | 'aborted',
    /**
     * Select one promotion attempt. Omit before when selecting an attempt.
     */
    attemptId?: string,
    /**
     * Pass next_before from the previous page with the same filters.
     */
    before?: string,
    /**
     * Maximum number of rollout attempts to return in this page.
     */
    limit?: number,
  }): CancelablePromise<ProductionRolloutHistory> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/rollouts/history',
      path: {
        'slug': slug,
      },
      query: {
        'status': status,
        'attempt_id': attemptId,
        'before': before,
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
        500: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Operator manual rollout recovery.
   * The operator escape hatch for a stuck canary rollout. Three
   * closed-set actions:
   *
   * - `advance`: bumps `canary_step` by 1, stamps
   * `canary_step_started_at = now()`, and redistributes the
   * traffic-split (largest-remainder Σ = 100). Requires the
   * rollout to be stuck (`canary_step_started_at` older than
   * the canned 30-minute stuck-after window). On a healthy
   * rollout the handler returns 409 `rollout_not_stuck`
   * with the suggestion "use --action promote instead".
   *
   * - `promote`: short-circuits the rollout to
   * `canary_step = canary_total_steps` and
   * `rollout_state = 'complete'`, with `traffic_percent = 100`
   * on the in-flight row + 0 on the siblings. No stuck-check;
   * this is the operator's "I'm sure, ship it" path.
   *
   * - `abort`: ordinary canaries transition synchronously to
   * `rollout_state = 'aborted'`. A zero-step service rollout instead
   * records a durable abort request and returns 202; the scheduler restores
   * the predecessor route, waits for gateway acknowledgement and
   * candidate request drain, then finalises the abort. `advance` and
   * `promote` are invalid for service rollouts. Emits a
   * `deploy.rolled_back` audit row for the operator intent.
   *
   * Returns the post-transition Deployment + the audit row id
   * so the operator's terminal can echo `audit_id=…`. Plan-tier
   * gated to Pro+ (Hobby / Free get 403
   * `plan_traffic_split_not_allowed`).
   *
   * For an exact canary abort, supply both `deployment_id` and
   * `expected_predecessor_deployment_id`. The older predecessor must
   * remain live and serving in the same app/scope. If its stored binding
   * release policy enforces verification, recovery checks that exact
   * recipient's fresh evidence and rechecks policy revisions and expiry
   * inside the recovery transaction. Missing or changed evidence leaves
   * traffic unchanged. Success restores the predecessor to 100 percent,
   * aborts the selected canary, and includes an exact recovery receipt.
   * For an exact service abort, the pinned predecessor may remain live
   * at zero weight after cutover. The response is 202 with a
   * `service_recovery` receipt confirming the durable request only.
   * APID checks that recipient and ready service capacity before publishing
   * routes; the scheduler then completes gateway acknowledgement and request drain.
   * GET the exact deployment to observe `service_rollout_handoff` progress
   * and bounded `bindings_check` blockers. Restarted workers resume the same
   * request and never substitute a different predecessor.
   *
   * @returns RolloutTransitionResponse The post-recovery deployment + audit row id.
   * @throws ApiError
   */
  public static recoverRollout({
    slug,
    requestBody,
    idempotencyKey,
    serviceAbortAttemptId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: RecoverRolloutRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
    /**
     * Opaque identity saved before an exact reviewed default or named-environment service abort.
     * Acceptance is recorded atomically with reverse-handoff intent. Accepted
     * repeats return 409 service_abort_attempt_accepted; a changed reviewed
     * request returns 409 service_abort_attempt_conflict. Read the retained
     * service-aborts receipt after a lost response; never replay accepted intent.
     * Named scopes require the complete project/environment release review and current
     * unprotected write admission. Unsupported recovery modes reject this header.
     *
     */
    serviceAbortAttemptId?: string,
  }): CancelablePromise<RolloutTransitionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/rollouts/recover',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
        'Service-Abort-Attempt-ID': serviceAbortAttemptId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Canary traffic splitting is unavailable on the Hobby / Free plan.`,
        404: `code: not_found`,
        409: `one of: rollout_not_stuck | rollout_state_invalid`,
        422: `action ∉ {advance, promote, abort} (closed-set check).`,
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
   * List scheduled releases.
   * The account's scheduled releases: pending ones first, soonest first, then the most recently ended.
   * @returns ScheduledReleaseListResponse The scheduled releases.
   * @throws ApiError
   */
  public static listScheduledReleases({
    app,
  }: {
    /**
     * Only this app's schedules.
     */
    app?: string,
  }): CancelablePromise<ScheduledReleaseListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/scheduled-releases',
      query: {
        'app': app,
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
   * List the account's deploy freezes.
   * The account's unlifted freezes that have not ended: active and upcoming windows, weekly windows and after-rollback policies. They cover the account's personal apps; a company organization's freezes are on `/v1/orgs/{slug}/freezes`. `app` narrows the list to the freezes covering one personal app; a company app is refused with 409.
   * @returns ListReleaseFreezesResponse The account's freezes.
   * @throws ApiError
   */
  public static listReleaseFreezes({
    app,
  }: {
    /**
     * Only freezes covering this app's slug.
     */
    app?: string,
  }): CancelablePromise<ListReleaseFreezesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/freezes',
      query: {
        'app': app,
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
   * Freeze production releases.
   * Creates a window, weekly or after-rollback freeze for one personal app or, without `app`, for every personal app of the account. While a freeze is active, new production deployments are refused with `release_frozen` unless the request carries `override_freeze`. A company app's freezes belong to its organization: naming one is refused with 409.
   * @returns ReleaseFreeze The freeze.
   * @throws ApiError
   */
  public static createReleaseFreeze({
    requestBody,
  }: {
    requestBody: CreateReleaseFreezeRequest,
  }): CancelablePromise<ReleaseFreeze> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/freezes',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Lift a deploy freeze.
   * Stops the freeze from withholding releases. Needs the admin scope (a signed-in session or an admin key); a deploy:write key gets 403. The freeze is kept, with who lifted it and when, for the audit trail. 404 `release_freeze_not_found` when no unlifted freeze has this ID.
   * @returns ReleaseFreeze The lifted freeze.
   * @throws ApiError
   */
  public static liftReleaseFreeze({
    id,
  }: {
    /**
     * The freeze's ID.
     */
    id: string,
  }): CancelablePromise<ReleaseFreeze> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/freezes/{id}',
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
   * Whether production releases of an app are frozen now.
   * Lists the freezes that would refuse a production release of the app now, and the freeze that starts next within a week.
   * @returns ReleaseFreezeStatus The app's freeze status.
   * @throws ApiError
   */
  public static getReleaseFreezeStatus({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ReleaseFreezeStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/freeze-status',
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
   * List the deploy freezes covering an app.
   * The app owner's unlifted freezes that have not ended, on all of its apps and on this app. A company app's freezes belong to its organization; a personal app's to its account. Requires `org.read_app` on a company app.
   * @returns ListReleaseFreezesResponse The freezes covering the app.
   * @throws ApiError
   */
  public static listAppReleaseFreezes({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ListReleaseFreezesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/freezes',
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
   * Freeze production releases of an app.
   * Creates a window, weekly or after-rollback freeze on the app, owned by the app's owner: the company organization of a company app. On a company app a member who deploys may create a window; weekly and after-rollback policies need an owner or admin (`org.manage_app_security`). `app` in the body must be empty or this app.
   * @returns ReleaseFreeze The freeze on the app, owned by the app's owner.
   * @throws ApiError
   */
  public static createAppReleaseFreeze({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateReleaseFreezeRequest,
  }): CancelablePromise<ReleaseFreeze> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/freezes',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Lift a deploy freeze on an app.
   * Lifts a freeze on this app. Needs the admin scope (a signed-in session or an admin key). Freezes on all of an owner's apps are lifted on `/v1/freezes/{id}` or `/v1/orgs/{slug}/freezes/{id}`. On a company app a member who deploys may lift a window they created; any other freeze needs an owner or admin. 404 `release_freeze_not_found` when no unlifted freeze on this app has this ID.
   * @returns ReleaseFreeze The lifted freeze on the app.
   * @throws ApiError
   */
  public static liftAppReleaseFreeze({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The ID of a freeze on this app.
     */
    id: string,
  }): CancelablePromise<ReleaseFreeze> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/freezes/{id}',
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
      },
    });
  }
  /**
   * List an app's release gates.
   * Gates on the app's SLOs, new error groups and custom metrics. The canary circuit breaker and the post-release watch abort or roll back a release that fails one.
   * @returns ListReleaseGatesResponse The app's release gates.
   * @throws ApiError
   */
  public static listReleaseGates({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ListReleaseGatesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/release-gates',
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
   * Add a release gate.
   * An slo gate names one of the app's SLOs; a new_errors gate counts error groups the release produced first; a custom_metric gate bounds a custom metric's average; an ai gate fails a release whose AI gateway calls got worse than its baseline's. Omitted numbers take Gregale's defaults.
   * @returns ReleaseGate The release gate.
   * @throws ApiError
   */
  public static createReleaseGate({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateReleaseGateRequest,
  }): CancelablePromise<ReleaseGate> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/release-gates',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Remove a release gate.
   * Needs the admin scope (a signed-in session or an admin key); a deploy:write key cannot remove the gates it deploys past. 404 `release_gate_not_found` when the app has no gate with this name.
   * @returns ReleaseGate The removed release gate.
   * @throws ApiError
   */
  public static deleteReleaseGate({
    slug,
    name,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The release gate's name.
     */
    name: string,
  }): CancelablePromise<ReleaseGate> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/release-gates/{name}',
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
      },
    });
  }
  /**
   * Read the app's required staged production checks.
   * @returns DeploymentCheckPolicy Current policy revision and required GitHub Actions jobs.
   * @throws ApiError
   */
  public static getDeploymentCheckPolicy({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<DeploymentCheckPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployment-check-policy',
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
   * Replace the app's required staged production checks.
   * Requires admin scope and MFA when enforced. A staged candidate under a changed policy must be staged again before first receiving traffic.
   * @returns DeploymentCheckPolicy The saved policy.
   * @throws ApiError
   */
  public static setDeploymentCheckPolicy({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SetDeploymentCheckPolicyRequest,
  }): CancelablePromise<DeploymentCheckPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/deployment-check-policy',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Read automatic promotion settings and the latest observed status.
   * @returns ReleaseAutomation The app's production release automation settings.
   * @throws ApiError
   */
  public static getReleaseAutomation({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ReleaseAutomation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/release-automation',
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
   * Enable, disable, or resume automatic promotion of staged releases.
   * Requires admin scope and MFA when enforced. Enabling or resuming applies to releases staged after the policy change. A production rollback pauses the policy.
   * @returns ReleaseAutomation The application’s saved automation policy and current state.
   * @throws ApiError
   */
  public static setReleaseAutomation({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SetReleaseAutomationRequest,
  }): CancelablePromise<ReleaseAutomation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/release-automation',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Show an app's release approval policy.
   * 404 `release_approval_policy_not_found` when the app does not require approvals.
   * @returns ReleaseApprovalPolicy The app's approval policy.
   * @throws ApiError
   */
  public static getReleaseApprovalPolicy({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ReleaseApprovalPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/release-approval-policy',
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
   * Require approvals for an app's production releases.
   * Creates or replaces the policy. Needs the admin scope (a signed-in session or an admin key). Each production release then waits in a canary stage until enough eligible people approve it. Organization owners and admins may change the policy. An app outside an organization always counts its owner's own approval.
   * @returns ReleaseApprovalPolicy The saved production approval requirements for this app.
   * @throws ApiError
   */
  public static setReleaseApprovalPolicy({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SetReleaseApprovalPolicyRequest,
  }): CancelablePromise<ReleaseApprovalPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/release-approval-policy',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Stop requiring release approvals.
   * Needs the admin scope (a signed-in session or an admin key). Releases waiting for approval continue on the canary's next step.
   * @returns void
   * @throws ApiError
   */
  public static deleteReleaseApprovalPolicy({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/release-approval-policy',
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
   * List an app's releases waiting for approval.
   * Releases in state waiting, and those past their timeout that the canary worker is about to abort.
   * @returns ListReleaseApprovalsResponse The waiting releases.
   * @throws ApiError
   */
  public static listReleaseApprovals({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ListReleaseApprovalsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/release-approvals',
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
   * List deployments across all apps on the account.
   * Newest first, ordered by creation time and then deployment ID, both
   * descending. Pass `next_cursor` as `before` to include ties. A legacy
   * timestamp excludes the entire timestamp from the next page.
   * Cleared deployments are omitted; their audit records are kept.
   *
   * @returns DeploymentListResponse A paginated list of deployments.
   * @throws ApiError
   */
  public static listDeployments({
    limit = 50,
    before,
    snapshot,
  }: {
    /**
     * Page size (1–200, default 50).
     */
    limit?: number,
    /**
     * Pass next_cursor from the previous account page to include tied deployments, or a legacy RFC3339Nano timestamp to exclude ties.
     */
    before?: string,
    /**
     * Send start on the first account page, then reuse its snapshot to exclude later inserts. App visibility is checked on every page.
     */
    snapshot?: string,
  }): CancelablePromise<DeploymentListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments',
      query: {
        'limit': limit,
        'before': before,
        'snapshot': snapshot,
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
   * List the latest deployment for each app on the account.
   * Returns at most one deployment for every non-deleted app owned by the
   * authenticated account. Items are ordered newest first by `created_at`,
   * with deployment ID as the stable tie-breaker.
   *
   * @returns LatestDeploymentsByAppResponse The latest deployment for each deployed app.
   * @throws ApiError
   */
  public static listLatestDeploymentsByApp(): CancelablePromise<LatestDeploymentsByAppResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/latest-by-app',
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
   * Fetch one deployment.
   * @returns DeploymentResponse The deployment.
   * @throws ApiError
   */
  public static getDeployment({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<DeploymentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}',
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
   * Set the per-deployment cold-wake floor.
   * Update the deployment's min_instances (closure). The only mutable field on a deployment post-create;
   * image / digest / overrides / sidecars stay immutable (a new
   * deployment is the canonical way to change them). Pass
   * min_instances=0 to inherit from the parent app's floor.
   * Validated against the parent app's plan MaxMinInstances cap.
   *
   * @returns DeploymentResponse The updated deployment.
   * @throws ApiError
   */
  public static updateDeploymentMinInstances({
    id,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody: {
      /**
       * Per-deployment cold-wake floor override. 0 = inherit from parent app.
       */
      min_instances: number;
    },
  }): CancelablePromise<DeploymentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/deployments/{id}',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `\`400 Bad Request\` — request body failed JSON decode or
        \`min_instances\` was outside the inclusive \`[0, plan_cap]\`
        range. Stable code \`min_instances_invalid\`.
        `,
        401: `code: unauthorized`,
        404: `code: not_found`,
        422: `\`422 Unprocessable Entity\` — request was syntactically valid
        but the parent app's plan refuses the override (e.g. a
        Free app PATCHing \`min_instances=1\`). Stable code
        \`plan_min_instances_not_allowed\`.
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
   * Soft-delete a deployment.
   * Deployment queue controls — soft-delete one deployment
   * row. Status is intentionally untouched (admin audit trail).
   * Live deployments return 409 with the cancel-live hint pointing
   * at `gregale deploys rollback`.
   *
   * @returns any Soft-deleted.
   * @throws ApiError
   */
  public static clearDeployment({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<any> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/deployments/{id}',
      path: {
        'id': id,
      },
      errors: {
        404: `code: not_found`,
        409: `Live deployments cannot be cleared.`,
      },
    });
  }
  /**
   * Reorder a pending deployment.
   * Deployment queue controls — update the priority of a
   * still-pending deployment. 0 = deploy immediately (top of
   * queue), 100 = FIFO default, 1000 = background rebuild.
   * Plan-gated (Hobby/Pro/Scale only); Free returns 402
   * `plan_reorder_disabled`. 409 if the deployment has already
   * moved off the pending queue.
   *
   * @returns any Reordered.
   * @throws ApiError
   */
  public static reorderDeployment({
    id,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody: {
      priority: number;
    },
  }): CancelablePromise<{
    id?: string;
    priority?: number;
  }> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/reorder',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        402: `Plan does not allow reorder.`,
        409: `Row is past the pending queue.`,
      },
    });
  }
  /**
   * Cancel a deployment.
   * Deployment queue controls — flip a deployment in
   * {pending, building, imaging, snapshotting} to "cancelled"
   * and cascade-cancel its in-flight builds. Live deployments
   * return 409 `deployment_cancel_live_forbidden` with the
   * rollback hint. Optional reason: user | auto_quota |
   * auto_health | system.
   *
   * @returns any Cancelled.
   * @throws ApiError
   */
  public static cancelDeployment({
    slug,
    id,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody?: CancelDeploymentRequest,
  }): CancelablePromise<{
    id?: string;
    status?: string;
    cancelled_at?: string;
    cancel_reason?: string;
    cancelled_builds?: Array<string>;
  }> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployments/{id}/cancel',
      path: {
        'slug': slug,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        404: `code: not_found`,
        409: `Live deployment cannot be cancelled.`,
      },
    });
  }
  /**
   * Bulk soft-delete terminal-but-not-current deployments.
   * Deployment queue controls — bulk soft-delete rows
   * in {superseded, failed, cancelled} older than the cutoff
   * (default 168h). Plan-gated (Free returns 402
   * `plan_reorder_disabled`). Retention
   * cap enforced inside the store so INV 3 stays satisfied.
   *
   * @returns ClearObsoleteReport Cleared.
   * @throws ApiError
   */
  public static clearObsoleteDeployments({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody?: {
      /**
       * Go duration (e.g. 168h).
       */
      older_than?: string;
    },
  }): CancelablePromise<ClearObsoleteReport> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployments/clear-obsolete',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        402: `code: plan_reorder_disabled — this plan does not include deployment queue controls.`,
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
   * Set the per-deployment traffic-split weight.
   * Update the deployment's traffic_percent.
   * uses the zero-siblings rebalance form: setting row R's
   * traffic_percent to N forces every other live row in the same
   * app to 0, keeping Σ = 100 by construction. Pro/Scale only —
   * Free/Hobby are rejected at 403 `plan_traffic_split_not_allowed`.
   * Range-check [0, 100] is enforced at the handler (422
   * `invalid_traffic_percent`). The Σ invariant is asserted
   * post-write as a defensive backstop (409
   * `traffic_percent_sum_invalid`).
   * Guarded MCP requests retain deploy.mcp_admission evidence in the deployment
   * audit timeline. Accepted evidence commits with traffic; rejected evidence
   * is saved after rollback. Audit-storage failure returns 503
   * mcp_admission_evidence_unavailable.
   * An optional expected_serving_deployment_id is checked under the
   * same live-row locks before rebalance. A stale expectation returns
   * 409 `traffic_serving_changed` without changing traffic.
   * An in-flight managed canary owns the app's traffic weights; direct
   * traffic changes during `pending` or `rolling_out` return 409
   * `traffic_change_during_canary` without changing traffic.
   * Promoting a candidate to 100% also returns 409
   * `mcp_task_compatibility_gate_blocked` when it lacks a live worker for
   * an outstanding MCP task handler version.
   * A default production expected_review also pins the latest deployment
   * and configuration under the write lock. It requires the original
   * serving deployment ID and a Deployment-Promotion-Attempt-ID. A changed
   * release review returns 409 `release_review_changed`.
   *
   * @returns DeploymentResponse The updated deployment with the new traffic_percent.
   * @throws ApiError
   */
  public static updateDeploymentTraffic({
    id,
    requestBody,
    deploymentPromotionAttemptId,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody: UpdateDeploymentTrafficRequest,
    /**
     * Opaque durable identity for guarded 100 percent promotion. An accepted retry returns 409 deployment_promotion_attempt_accepted without changing traffic; read its receipt separately. Never reuse it with another body.
     */
    deploymentPromotionAttemptId?: string,
  }): CancelablePromise<DeploymentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/deployments/{id}/traffic',
      path: {
        'id': id,
      },
      headers: {
        'Deployment-Promotion-Attempt-ID': deploymentPromotionAttemptId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `\`400 Bad Request\` — request body failed JSON decode.
        `,
        401: `code: unauthorized`,
        403: `\`403 Forbidden\` — the account's plan refuses traffic
        splitting (Free / Hobby). Stable code
        \`plan_traffic_split_not_allowed\`.
        `,
        404: `code: not_found`,
        409: `\`409 Conflict\` — the post-write Σ invariant check tripped
        (\`traffic_percent_sum_invalid\`), the optional
        expected_serving_deployment_id was stale
        (\`traffic_serving_changed\`), or an in-flight managed canary
        owns traffic (\`traffic_change_during_canary\`), or MCP task handler
        compatibility blocks a 100% promotion
        (\`mcp_task_compatibility_gate_blocked\`). These checks run before
        mutation; a sum-invariant failure rolls back all tentative updates.
        `,
        422: `\`422 Unprocessable Entity\` — \`traffic_percent\` was
        outside the inclusive \`[0, 100]\` range. Stable code
        \`invalid_traffic_percent\`.
        `,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `MCP traffic admission evidence could not be committed (mcp_admission_evidence_unavailable). Inspect traffic before retrying.`,
      },
    });
  }
  /**
   * Promote a deployment after an atomic bindings check.
   * Available on all supported plans. Evaluate the exact live, materialized candidate using
   * the bindings preflight policy, then compare its binding/configuration,
   * probe and runtime revision inside the traffic transaction. Blockers,
   * expired evidence or changed observations return 409 without changing
   * traffic. No probes or restarts are scheduled. Queue/outbound probe
   * coverage requires an explicit allow_unsupported waiver and remains
   * partial. A successful receipt confirms the applied policy and check.
   * An optional serving expectation is checked under the traffic locks.
   * An already promoted target still requires a passed bindings check;
   * it returns an idempotent receipt without requiring the previous
   * deployment to remain at 100%. Active managed canaries cannot be bypassed.
   * This dedicated route prevents older servers from ignoring the bindings gate.
   * For require_application_ack use promote-with-application-ack so an older
   * server cannot silently ignore the new policy field.
   *
   * @returns BindingPromotionResponse Promoted deployment and the server-enforced bindings check.
   * @throws ApiError
   */
  public static promoteDeploymentWithBindings({
    id,
    requestBody,
  }: {
    /**
     * Deployment UUID in canonical or 32-hex form.
     */
    id: string,
    requestBody: BindingPromotionRequest,
  }): CancelablePromise<BindingPromotionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/promote',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `Invalid JSON request.`,
        401: `code: unauthorized`,
        403: `Traffic promotion is not allowed by the account plan or token scope.`,
        404: `code: not_found`,
        409: `Bindings check failed or changed, target is unavailable, serving expectation changed, or a managed canary owns traffic. Binding failures include a structured bindings_check report.`,
        422: `Invalid policy duration or deployment identifier.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        500: `The check or transaction could not complete; traffic is unchanged.`,
        503: `The binding catalogs cannot enforce the promotion fence.`,
      },
    });
  }
  /**
   * Prepare saved GET routes and move all production traffic to the candidate.
   * Requires deployment and cache permissions. After release and binding checks pass, captures the saved routes from the running zero-traffic candidate. Every serving gateway stages the responses before the traffic change and prepared cache publication commit together.
   * @returns BindingPromotionResponse Promotion committed with the prepared cache publication.
   * @throws ApiError
   */
  public static promoteDeploymentWithPreparedCache({
    id,
    requestBody,
  }: {
    /**
     * The deployment ID of the selected production candidate.
     */
    id: string,
    requestBody: PreparedCachePromotionRequest,
  }): CancelablePromise<BindingPromotionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/promote-with-prepared-cache',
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
        409: `Preparation or a release check blocked promotion. Cache-specific failures have code cache_prepared_promotion_blocked.`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        500: `The release checks or traffic transaction could not complete.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Promote after atomic bindings and application acknowledgement checks.
   * Always require current version-bound application acknowledgements from
   * every authorized resident workload of PostgreSQL and object-storage
   * bindings in the candidate scope, including a resident candidate target
   * for each binding. Missing, stale, failed, disabled or unknown receipts
   * block promotion. Application receipts are self-attestations, distinct
   * from connectivity probes and guest projection/signal outcomes.
   * require_application_ack is forced true even if the request omits it or
   * supplies false. All normal bindings checks, permissions and atomic
   * traffic fences also apply. Changes to credentials, authorized workload
   * rosters, reload support or receipts invalidate the check at the write.
   * Use this route for strict promotion; older servers return 404 before
   * changing traffic. Never fall back to the ordinary promotion route.
   *
   * @returns BindingPromotionResponse Traffic receipt confirming bindings checks and required current application acknowledgements.
   * @throws ApiError
   */
  public static promoteDeploymentWithApplicationAck({
    id,
    requestBody,
  }: {
    /**
     * Candidate UUID for strict adoption promotion; canonical and compact hexadecimal forms are accepted.
     */
    id: string,
    requestBody: BindingPromotionRequest,
  }): CancelablePromise<BindingPromotionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/promote-with-application-ack',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `The strict promotion policy body could not be decoded.`,
        401: `code: unauthorized`,
        403: `Strict adoption promotion requires an eligible account and deployment write permission.`,
        404: `code: not_found`,
        409: `The strict binding/application policy failed or changed, or the candidate, serving expectation or managed canary prevents promotion. A bindings_check report accompanies adoption failures.`,
        422: `The strict promotion request supplied an invalid evidence age or deployment expectation.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        500: `Application adoption promotion could not finish its observation read or traffic transaction.`,
        503: `Strict promotion cannot share a transaction fence across its binding catalogs and traffic backend.`,
      },
    });
  }
  /**
   * Read the current stage's profiling gate and retained evidence.
   * Read-only owned-deployment decision. Source links are derived from deployment commits; this request never queries the profiling backend.
   * @returns ProfileCanaryGateDecision Current profiling gate decision, frozen windows and route code evidence.
   * @throws ApiError
   */
  public static getDeploymentProfileCanaryGate({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<ProfileCanaryGateDecision> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/canary/profile-gate',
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * List recent regression suite runs for a release.
   * @returns APISandboxSuiteRunsResponse Recent runs and their progress.
   * @throws ApiError
   */
  public static listApiSandboxSuiteRuns({
    id,
  }: {
    /**
     * UUID of the candidate deployment held before its release command.
     */
    id: string,
  }): CancelablePromise<APISandboxSuiteRunsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/approvals/sandbox-suite-runs',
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
   * Read one suite run and its scenario results.
   * @returns APISandboxSuiteRunReport Scenario results and current verdict.
   * @throws ApiError
   */
  public static getApiSandboxSuiteRun({
    id,
    run,
  }: {
    /**
     * UUID of the candidate deployment held before its release command.
     */
    id: string,
    /**
     * Client-generated run UUID.
     */
    run: string,
  }): CancelablePromise<APISandboxSuiteRunReport> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/approvals/sandbox-suite-runs/{run}',
      path: {
        'id': id,
        'run': run,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Queue the app's regression suite for a held build and live baseline.
   * Pins the deployment artifacts and current library scenario revisions. Each scenario runs in a fresh pair of sandboxes. Reuse the run UUID and the same inputs to retry.
   * @returns APISandboxSuiteRunReport Existing run for this UUID.
   * @throws ApiError
   */
  public static createApiSandboxSuiteRun({
    id,
    run,
    requestBody,
  }: {
    /**
     * UUID of the candidate deployment held before its release command.
     */
    id: string,
    /**
     * Client-generated run UUID.
     */
    run: string,
    requestBody: APISandboxSuiteRunRequest,
  }): CancelablePromise<APISandboxSuiteRunReport> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/deployments/{id}/approvals/sandbox-suite-runs/{run}',
      path: {
        'id': id,
        'run': run,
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
   * List sandbox checks for a release approval.
   * Lists prior checks and the current availability, serving baseline, and saved scenario. Inspect each check verdict for stale evidence.
   * @returns APISandboxApprovalChecksResponse Sandbox approval evidence.
   * @returns Problem The sandbox operation returned an HTTP problem.
   * @throws ApiError
   */
  public static listSandboxApprovalChecks({
    id,
  }: {
    /**
     * UUID of the candidate deployment held before its release command.
     */
    id: string,
  }): CancelablePromise<APISandboxApprovalChecksResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/approvals/sandbox-checks',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Read a sandbox approval check.
   * Use the top-level verdict. It becomes stale if the candidate artifact, production baseline, or baseline scenario changes. The nested comparison preserves historical run receipts.
   * @returns APISandboxApprovalCheck The selected comparison and its current approval verdict.
   * @returns Problem The sandbox operation returned an HTTP problem.
   * @throws ApiError
   */
  public static getSandboxApprovalCheck({
    id,
    check,
  }: {
    /**
     * UUID of the candidate deployment held before its release command.
     */
    id: string,
    /**
     * Client-generated UUID of the comparison attached to the approval.
     */
    check: string,
  }): CancelablePromise<APISandboxApprovalCheck | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/approvals/sandbox-checks/{check}',
      path: {
        'id': id,
        'check': check,
      },
    });
  }
  /**
   * Compare the held build with the current serving release in two sandboxes.
   * Uses the live baseline and scenario revision returned by the list endpoint. The production release must still be waiting before its release command. Reuse the check UUID and original inputs to retry.
   * @returns APISandboxApprovalCheck The same check already exists.
   * @returns Problem The sandbox operation returned an HTTP problem.
   * @throws ApiError
   */
  public static createSandboxApprovalCheck({
    id,
    check,
    requestBody,
  }: {
    /**
     * UUID of the candidate deployment held before its release command.
     */
    id: string,
    /**
     * Client-generated UUID of the comparison attached to the approval.
     */
    check: string,
    requestBody: APISandboxComparisonRequest,
  }): CancelablePromise<APISandboxApprovalCheck | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/deployments/{id}/approvals/sandbox-checks/{check}',
      path: {
        'id': id,
        'check': check,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Show a release's approvals.
   * The release's approval state, the decisions so far, and when its wait expires.
   * @returns ReleaseApprovalStatus The release's approval status.
   * @throws ApiError
   */
  public static getReleaseApproval({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<ReleaseApprovalStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/approvals',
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
   * Approve or reject a release.
   * Records one decision per person. An approval needs a signed-in dashboard session: 403 `release_approval_session_required` to an API key or token, with the release's approval page as the hint; a rejection is accepted from either. A rejection is final and aborts the rollout, restoring the previous release. 403 `release_approval_self` when the deployer approves their own release and the policy does not allow it; 409 `release_approval_decided` for a second decision or a release that no longer accepts one.
   * @returns ReleaseApprovalStatus The release's approval status after the decision.
   * @throws ApiError
   */
  public static decideReleaseApproval({
    id,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody: DecideReleaseApprovalRequest,
  }): CancelablePromise<ReleaseApprovalStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/approvals',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Record a database check after a release command with an unknown outcome.
   * A release command that started but ended without an exit code (its worker was lost, it timed out or it was cancelled while running) may have changed the database partly. Until a person checks the database and records it here, or a later release command of the same scope succeeds, the app's next release fails with `release_outcome_uncertain` before its own command runs. 409 when this release's command never ran, ended with a known exit, or was checked already.
   * @returns ReleaseOutcomeCheck The recorded check.
   * @throws ApiError
   */
  public static recordReleaseOutcomeCheck({
    id,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody: RecordReleaseOutcomeCheckRequest,
  }): CancelablePromise<ReleaseOutcomeCheck> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/release-outcome',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Show what changed between two releases.
   * Compares the code, configuration keys, packages, runtime settings and release command of two releases of one app. Never returns variable values, secret fingerprints or SBOM files. A section whose history is missing reports known=false with a note.
   * @returns ReleaseDiff The release diff.
   * @throws ApiError
   */
  public static getReleaseDiff({
    id,
    against,
    activation,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * Choose an exact baseline release of this app. The default uses the earliest recorded serving baseline when available.
     */
    against?: string,
    /**
     * Select a committed project activation by receipt ID or project release ID. This selection is exclusive with against.
     */
    activation?: string,
  }): CancelablePromise<ReleaseDiff> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/diff',
      path: {
        'id': id,
      },
      query: {
        'against': against,
        'activation': activation,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Make a link for your own comments on a preview.
   * Opens the newest release the pull request's preview serves. Comments appear under the caller's name. Works for 7 days while that release serves. 409 `preview_not_serving` without a ready preview, and `preview_comments_closed` when browsers cannot open it.
   * @returns PreviewCommentLink Your link; its address is shown once.
   * @throws ApiError
   */
  public static createPreviewCommentLink({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreatePreviewCommentLinkRequest,
  }): CancelablePromise<PreviewCommentLink> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/preview-comment-links',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * End the comment links of an app's previews.
   * Comments that were written stay.
   * @returns PreviewCommentLinksRevoked How many links ended.
   * @throws ApiError
   */
  public static revokePreviewCommentLinks({
    slug,
    pullRequest,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Only links of this pull request.
     */
    pullRequest?: number,
  }): CancelablePromise<PreviewCommentLinksRevoked> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/preview-comment-links',
      path: {
        'slug': slug,
      },
      query: {
        'pull_request': pullRequest,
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
   * Make a link for reviewers who have no account.
   * Needs the admin scope. Everyone who has the link can view the preview and comment under a name they type.
   * @returns PreviewCommentLink The link to share; its address is shown once.
   * @throws ApiError
   */
  public static createExternalPreviewCommentLink({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreatePreviewCommentLinkRequest,
  }): CancelablePromise<PreviewCommentLink> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/preview-comment-links/external',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * List reviewers' comments on an app's previews.
   * The newest 200, newest first.
   * @returns PreviewCommentList The comments.
   * @throws ApiError
   */
  public static listPreviewComments({
    slug,
    pullRequest,
    state,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Only comments on this pull request.
     */
    pullRequest?: number,
    /**
     * Only comments in this state.
     */
    state?: 'open' | 'resolved',
  }): CancelablePromise<PreviewCommentList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/preview-comments',
      path: {
        'slug': slug,
      },
      query: {
        'pull_request': pullRequest,
        'state': state,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Resolve a comment or open it again.
   * The comment on the pull request changes too. A comment that is in the state already answers as it is.
   * @returns PreviewComment The changed comment.
   * @throws ApiError
   */
  public static updatePreviewComment({
    slug,
    id,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The comment's ID.
     */
    id: string,
    requestBody: UpdatePreviewCommentRequest,
  }): CancelablePromise<PreviewComment> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/apps/{slug}/preview-comments/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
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
   * Show how an agent tests an app's previews.
   * `enabled` is false when the app has no tester.
   * @returns PreviewTester The tester's settings.
   * @throws ApiError
   */
  public static getPreviewTester({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<PreviewTester> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/preview-tester',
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
   * Have an agent test an app's pull request previews.
   * Turns the tester on or replaces its settings. Needs the admin scope and a plan with browser runs. The agent uses the account's own AI integration, and its browser time counts as sandbox usage.
   * @returns PreviewTester The tester's saved settings.
   * @throws ApiError
   */
  public static setPreviewTester({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SetPreviewTesterRequest,
  }): CancelablePromise<PreviewTester> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/preview-tester',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Stop testing an app's previews.
   * Needs the admin scope. A test that runs goes on; one that waits fails.
   * @returns void
   * @throws ApiError
   */
  public static deletePreviewTester({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/preview-tester',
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
   * List the tests of an app's previews.
   * The newest 50, newest first.
   * @returns PreviewTestList The tests.
   * @throws ApiError
   */
  public static listPreviewTests({
    slug,
    pullRequest,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Only tests of this pull request.
     */
    pullRequest?: number,
  }): CancelablePromise<PreviewTestList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/preview-tests',
      path: {
        'slug': slug,
      },
      query: {
        'pull_request': pullRequest,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Have an agent test a pull request's preview.
   * Tests the newest release the preview serves. 409 `preview_tester_off` without settings, `preview_not_serving` without a ready preview, and `preview_test_active` while another test of the pull request goes on.
   * @returns PreviewTest The queued test.
   * @throws ApiError
   */
  public static createPreviewTest({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreatePreviewTestRequest,
  }): CancelablePromise<PreviewTest> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/preview-tests',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Show what the agent found.
   * The report's text is a model's, about pages it read.
   * @returns PreviewTest The test.
   * @throws ApiError
   */
  public static getPreviewTest({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The test's ID.
     */
    id: string,
  }): CancelablePromise<PreviewTest> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/preview-tests/{id}',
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
   * Stop a test.
   * Ends its browser run too. A test that ended answers as it is.
   * @returns PreviewTest The stopped test.
   * @throws ApiError
   */
  public static cancelPreviewTest({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The ID of the test to stop.
     */
    id: string,
  }): CancelablePromise<PreviewTest> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/preview-tests/{id}/cancel',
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
      },
    });
  }
  /**
   * Get a problem's screenshot.
   * Screenshots are kept for 24 hours after the test.
   * @returns binary The screenshot.
   * @throws ApiError
   */
  public static getPreviewTestPicture({
    slug,
    id,
    picture,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The ID of the test with the problem.
     */
    id: string,
    /**
     * The picture number of a problem in the report.
     */
    picture: number,
  }): CancelablePromise<Blob> {
    return __request(this?.clientConfig ?? OpenAPI, {
      responseType: 'blob',
      method: 'GET',
      url: '/v1/apps/{slug}/preview-tests/{id}/pictures/{picture}',
      path: {
        'slug': slug,
        'id': id,
        'picture': picture,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Show which pages are compared when an app is released.
   * `enabled` is false when the app's releases are not checked.
   * @returns VisualCheckSettings The app's visual check settings.
   * @throws ApiError
   */
  public static getVisualCheckSettings({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<VisualCheckSettings> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/visual-check',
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
   * Compare an app's pages in each production release.
   * Turns the check on or replaces its settings. Needs the admin scope and a plan with sandbox browsers. After each production release goes live, a sandbox browser opens the pages in the serving release and in the new one; its time counts as the account's sandbox usage. With `hold`, a release that looks different stays in its first canary stage until someone accepts it.
   * @returns VisualCheckSettings The saved visual check settings.
   * @throws ApiError
   */
  public static setVisualCheckSettings({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SetVisualCheckRequest,
  }): CancelablePromise<VisualCheckSettings> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/visual-check',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Stop comparing an app's pages.
   * Needs the admin scope. A release held by its visual check goes on at the canary's next step.
   * @returns void
   * @throws ApiError
   */
  public static deleteVisualCheckSettings({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/visual-check',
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
   * Show what looks different in a release.
   * 404 when the release was not checked: the check was off, or the release never went live in production.
   * @returns VisualCheck The release's visual check.
   * @throws ApiError
   */
  public static getVisualCheck({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<VisualCheck> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/visual-check',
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
   * Accept how a release looks.
   * A release held by its visual check goes on at the canary's next step. The first acceptance stands. 409 `visual_check_not_ready` while the pages are still compared.
   * @returns VisualCheck The accepted visual check.
   * @throws ApiError
   */
  public static acceptVisualCheck({
    id,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody?: AcceptVisualCheckRequest,
  }): CancelablePromise<VisualCheck> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/visual-check/accept',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Download a picture of a checked page.
   * A JPEG of the whole page. `difference` is the page in the new release with what changed in red. Pictures are deleted 30 days after the check once the release no longer serves.
   * @returns binary The picture.
   * @throws ApiError
   */
  public static getVisualCheckPicture({
    id,
    page,
    picture,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * The page's place in the check, from 1.
     */
    page: number,
    /**
     * Which picture of the page.
     */
    picture: 'before' | 'after' | 'difference',
  }): CancelablePromise<Blob> {
    return __request(this?.clientConfig ?? OpenAPI, {
      responseType: 'blob',
      method: 'GET',
      url: '/v1/deployments/{id}/visual-check/pages/{page}/{picture}',
      path: {
        'id': id,
        'page': page,
        'picture': picture,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Show where an app's release notes are sent.
   * enabled is false when they are not sent. last is the newest release announced and how its channels took it.
   * @returns ReleaseNotesDelivery The app's release notes delivery.
   * @throws ApiError
   */
  public static getReleaseNotesDelivery({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ReleaseNotesDelivery> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/release-notes-delivery',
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
   * Send an app's release notes when a release takes over.
   * Turns delivery on or replaces its channels. Each production release that takes over from then on is announced once. Webhooks get the notes when their event filter names release.notes.ready; without notify_channels at least one such webhook must exist. Needs the admin scope (a signed-in session or an admin key).
   * @returns ReleaseNotesDelivery The saved delivery.
   * @throws ApiError
   */
  public static setReleaseNotesDelivery({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SetReleaseNotesDeliveryRequest,
  }): CancelablePromise<ReleaseNotesDelivery> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/release-notes-delivery',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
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
   * Stop sending an app's release notes.
   * Succeeds when they were not sent. Needs the admin scope (a signed-in session or an admin key).
   * @returns void
   * @throws ApiError
   */
  public static deleteReleaseNotesDelivery({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/release-notes-delivery',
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
   * List what a release's new SQL migrations can break.
   * Compares the SQL migrations of a source deploy that has a release command with those of the release that was serving, and lists new statements that can break that release or lock a table it uses. The status is not_checked for other deployments.
   * @returns MigrationCheck The migration check.
   * @throws ApiError
   */
  public static getMigrationCheck({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<MigrationCheck> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/migration-check',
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
   * List what a release brought.
   * Returns the commits, pull requests and authors since the release before it, and the release diff. Commits need the project's GitHub repository to be connected; otherwise commits_known is false and commits_note says why.
   * @returns ReleaseNotes The release notes.
   * @throws ApiError
   */
  public static getReleaseNotes({
    id,
    against,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * Start from this release of the app instead of the one that served before.
     */
    against?: string,
  }): CancelablePromise<ReleaseNotes> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/release-notes',
      path: {
        'id': id,
      },
      query: {
        'against': against,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Read a release's newest AI summary.
   * @returns ReleaseNotesSummary The newest summary, which may still be written.
   * @throws ApiError
   */
  public static getReleaseNotesSummary({
    id,
    against,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * The earlier release the summary starts from.
     */
    against?: string,
  }): CancelablePromise<ReleaseNotesSummary> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/release-notes/summary',
      path: {
        'id': id,
      },
      query: {
        'against': against,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Ask an AI model to summarize a release's commits.
   * Sends commit subjects and pull request titles to a model. A Gregale-supplied model is paid from the account's AI allowance; integration_id uses the account's own provider key. An unfinished summary is returned instead of starting another.
   * @returns ReleaseNotesSummary The summary that exists already.
   * @throws ApiError
   */
  public static createReleaseNotesSummary({
    id,
    idempotencyKey,
    requestBody,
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
    requestBody?: CreateReleaseNotesSummaryRequest,
  }): CancelablePromise<ReleaseNotesSummary> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/release-notes/summary',
      path: {
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `There are no commits to summarize, or they cannot be read.`,
        422: `No usable AI model was named.`,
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
   * Review a failed Actions job on the exact staged deployment.
   * Saves a review for the current zero-traffic candidate and its policy revision. Requires deployment write access and MFA when enforced.
   * @returns DeploymentCheckRetry Review or existing retry receipt for the exact job attempt.
   * @throws ApiError
   */
  public static planDeploymentCheckRetry({
    id,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody: DeploymentCheckRetryRequest,
  }): CancelablePromise<DeploymentCheckRetry> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/check-retries',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Resume a staged deployment check retry receipt.
   * Observes a newer attempt for the reviewed GitHub job, including after an interrupted response. Reading a receipt never sends a rerun.
   * @returns DeploymentCheckRetry The saved retry receipt and any observed GitHub attempt.
   * @throws ApiError
   */
  public static getDeploymentCheckRetry({
    id,
    retryId,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the saved deployment check retry to read.
     */
    retryId: string,
  }): CancelablePromise<DeploymentCheckRetry> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/check-retries/{retry_id}',
      path: {
        'id': id,
        'retry_id': retryId,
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
   * Request a rerun of the reviewed Actions job.
   * Requires deployment write access, MFA when enforced, and Actions write access for the GitHub App. GitHub also reruns any dependent jobs. Repeating the request reads the same receipt.
   * @returns DeploymentCheckRetry The retry receipt with the provider acknowledgement or observed attempt.
   * @throws ApiError
   */
  public static applyDeploymentCheckRetry({
    id,
    retryId,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the reviewed deployment check retry to apply.
     */
    retryId: string,
  }): CancelablePromise<DeploymentCheckRetry> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/check-retries/{retry_id}/apply',
      path: {
        'id': id,
        'retry_id': retryId,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Open an exact PR preview or find saved rebuilds.
   * Supply either url or both repo and commit_sha. A preview deployment link returns the authorized preview and its stored evidence. A GitHub pull request or rebuild link returns app-authorized rebuild choices; supply an offered rebuild_id to select one against that link. Commit lookup can be narrowed by app or deployment_id. When an exact preview is selected, supply both build_id and after_seq to resume its build output.
   * @returns any The exact preview release or matching saved rebuild receipts.
   * @throws ApiError
   */
  public static resolveReleaseRebuild({
    url,
    repo,
    commitSha,
    app,
    deploymentId,
    buildId,
    afterSeq,
    rebuildId,
    appId,
  }: {
    /**
     * Preview deployment, GitHub pull request, or rebuild link. Use instead of repo and commit_sha.
     */
    url?: string,
    /**
     * GitHub owner and repository name or HTTPS repository URL. Use with commit_sha.
     */
    repo?: string,
    /**
     * Full commit SHA for commit lookup.
     */
    commitSha?: string,
    /**
     * Optional parent app slug for commit lookup.
     */
    app?: string,
    /**
     * Optional exact preview deployment for commit lookup. Required when resuming build output by commit.
     */
    deploymentId?: string,
    /**
     * Exact build ID for an exact preview deployment. Use with after_seq.
     */
    buildId?: string,
    /**
     * Last printed build log sequence as a decimal string. Use 0 to start at the oldest retained line.
     */
    afterSeq?: string,
    /**
     * A rebuild ID offered by a previous lookup of the same link.
     */
    rebuildId?: string,
    /**
     * Optional app IDs that narrow the existing access scope.
     */
    appId?: Array<string>,
  }): CancelablePromise<(ReleaseRebuildLookup | PreviewReleaseLookup)> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/releases/rebuild-lookup',
      query: {
        'url': url,
        'repo': repo,
        'commit_sha': commitSha,
        'app': app,
        'deployment_id': deploymentId,
        'build_id': buildId,
        'after_seq': afterSeq,
        'rebuild_id': rebuildId,
        'app_id': appId,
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
   * Review a rebuild of an exact GitHub deployment.
   * Pins the original commit and build root, current production release and check policy, and the selected build cache mode. Applying stages a new release at zero traffic.
   * @returns DeploymentRebuild Saved rebuild review.
   * @throws ApiError
   */
  public static planDeploymentRebuild({
    id,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody: DeploymentRebuildRequest,
  }): CancelablePromise<DeploymentRebuild> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/rebuilds',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Resume a deployment rebuild receipt.
   * Returns the saved review and the exact deployment and build if queued. Never starts a build.
   * @returns DeploymentRebuild Saved review or accepted receipt with current build status.
   * @throws ApiError
   */
  public static getDeploymentRebuild({
    id,
    rebuildId,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the saved rebuild to inspect.
     */
    rebuildId: string,
  }): CancelablePromise<DeploymentRebuild> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/rebuilds/{rebuild_id}',
      path: {
        'id': id,
        'rebuild_id': rebuildId,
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
   * Stage a fresh build of the reviewed GitHub commit.
   * Requires verified email and deployment write access. Reuse the same receipt ID to resume an interrupted submission. The rebuild starts with zero production traffic and its own verification.
   * @returns DeploymentRebuild Current receipt after a concurrent submission.
   * @throws ApiError
   */
  public static applyDeploymentRebuild({
    id,
    rebuildId,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the reviewed rebuild to start.
     */
    rebuildId: string,
  }): CancelablePromise<DeploymentRebuild> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/rebuilds/{rebuild_id}/apply',
      path: {
        'id': id,
        'rebuild_id': rebuildId,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * List recorded project activations for a deployment.
   * Returns committed graph switches, newest first. Receipts survive graph expiration and identify unavailable baselines.
   * @returns ReleaseDiffActivationPage The activation history page.
   * @throws ApiError
   */
  public static listReleaseDiffActivations({
    id,
    after,
    limit = 20,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * Opaque next-page cursor returned by the previous page.
     */
    after?: string,
    /**
     * Maximum number of deployment serving events to return.
     */
    limit?: number,
  }): CancelablePromise<ReleaseDiffActivationPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/diff/activations',
      path: {
        'id': id,
      },
      query: {
        'after': after,
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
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
   * Show a release's phase and history.
   * Composes what Gregale recorded about one release into a phase, a one-line summary and its events, oldest first: creation, schedule, approvals, rollout start, each canary step with the decision and gate results behind it, holds, completion, the post-release watch, abort or rollback, and the release that replaced it. Reads at most 500 audit rows; truncated=true means older history was left out.
   * @returns ReleaseTimeline The release timeline.
   * @throws ApiError
   */
  public static getReleaseTimeline({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<ReleaseTimeline> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/timeline',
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
   * Read the delivery impact of a release routing incident.
   * Reads retained receipts published by the release's app and compares them with tested subscription declarations. Reports original delivery proof, receipt links, and coverage limits. Requires the same MFA and read scope as the event receipt API.
   * @returns ReleaseEventRoutingImpact Delivery impact and receipt coverage.
   * @throws ApiError
   */
  public static getReleaseEventRoutingImpact({
    id,
    incidentId,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the routing incident recorded for this deployment.
     */
    incidentId: string,
  }): CancelablePromise<ReleaseEventRoutingImpact> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/event-routing-incidents/{incident_id}/impact',
      path: {
        'id': id,
        'incident_id': incidentId,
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
   * Preview confirmed misses from a restored routing incident.
   * Pages through the restored incident window from newest to oldest. Lists retained receipts that omitted the tested subscriber or have a confirmed pre-enqueue routing failure. Reports evidence coverage for the page. Requires read access to the publisher and tested subscriber.
   * @returns ReleaseEventRoutingRecoveryPreview Confirmed misses and their approval selections.
   * @throws ApiError
   */
  public static previewReleaseEventRoutingRecovery({
    id,
    incidentId,
    after,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the routing incident recorded for this deployment.
     */
    incidentId: string,
    /**
     * Continuation cursor returned by the previous page for this incident window.
     */
    after?: string,
  }): CancelablePromise<ReleaseEventRoutingRecoveryPreview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery',
      path: {
        'id': id,
        'incident_id': incidentId,
      },
      query: {
        'after': after,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Approve selected misses from a restored routing incident.
   * Rechecks the tested route and the selected receipts before staging. Approving the same receipt selection again returns the original job.
   * @returns EventReplayBackfillJobResponse The targeted backfill job.
   * @throws ApiError
   */
  public static applyReleaseEventRoutingRecovery({
    id,
    incidentId,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the routing incident recorded for this deployment.
     */
    incidentId: string,
    requestBody: ReleaseEventRecoveryRequest,
  }): CancelablePromise<EventReplayBackfillJobResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery',
      path: {
        'id': id,
        'incident_id': incidentId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Read approved recovery items for a routing incident.
   * Pages through retained approved items in descending acceptance order, including unwatched receipts. Reads live routing state and exact handler evidence. Requires read access to the publisher and tested subscriber.
   * @returns ReleaseEventRoutingRecoveryStatus Current recovery progress for the approved items on this page.
   * @throws ApiError
   */
  public static getReleaseEventRoutingRecoveryStatus({
    id,
    incidentId,
    after,
    limit = 50,
    retryableOnly = false,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the routing incident recorded for this deployment.
     */
    incidentId: string,
    /**
     * Continuation cursor for the same incident and filter.
     */
    after?: string,
    /**
     * Maximum number of approved recovery items returned on this page.
     */
    limit?: number,
    /**
     * Return failures with a retained routing retry path and deferred retries waiting for capacity.
     */
    retryableOnly?: boolean,
  }): CancelablePromise<ReleaseEventRoutingRecoveryStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/status',
      path: {
        'id': id,
        'incident_id': incidentId,
      },
      query: {
        'after': after,
        'limit': limit,
        'retryable_only': retryableOnly,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Retry routing for one approved recovery item.
   * Requeues the observed failed attempt in its original backfill. With defer_on_capacity, Gregale saves eligible attempts that hit the active backfill limit for processing when capacity opens. Gregale rechecks the original acceptance, failed routing generation, and current tested route before requeuing. Requires deploy access to the publisher and tested subscriber.
   * @returns EventReplayBackfillRetryResponse The selected item was returned to pending routing or saved to wait for backfill capacity.
   * @throws ApiError
   */
  public static retryReleaseEventRoutingRecoveryItem({
    id,
    incidentId,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the routing incident recorded for this deployment.
     */
    incidentId: string,
    requestBody: ReleaseEventRoutingRecoveryRetryRequest,
  }): CancelablePromise<EventReplayBackfillRetryResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry',
      path: {
        'id': id,
        'incident_id': incidentId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * List handler retry selections across a routing incident.
   * Returns up to 20 selections per page, newest first, with each selection's batch_id. Requires read access to the publisher and tested subscriber. A filtered page may contain no matches and still have a next_cursor for older selections.
   * @returns ReleaseEventRoutingHandlerRetrySelectionPage Selection summaries with batch IDs, progress, final counts when available, and links to saved results.
   * @throws ApiError
   */
  public static listReleaseEventRoutingIncidentHandlerRetrySelections({
    id,
    incidentId,
    filter,
    after,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the routing incident recorded for this deployment.
     */
    incidentId: string,
    /**
     * Match selections with at least one item in the requested outcome. The needs_attention filter matches historical failures without a confirmed follow-up success, including failures with a follow-up still pending. Omit to list all selections.
     */
    filter?: 'in_progress' | 'failed' | 'unavailable' | 'needs_attention',
    /**
     * The next_cursor from the previous page for this incident. Keep the same filter when continuing.
     */
    after?: string,
  }): CancelablePromise<ReleaseEventRoutingHandlerRetrySelectionPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-handlers',
      path: {
        'id': id,
        'incident_id': incidentId,
      },
      query: {
        'filter': filter,
        'after': after,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List saved routing recovery retry batches for an incident.
   * Returns the newest batches first. Requires read access to the publisher and tested subscriber.
   * @returns ReleaseEventRoutingRetryBatchPage A page of saved retry batches and current progress counts.
   * @throws ApiError
   */
  public static listReleaseEventRoutingRetryBatches({
    id,
    incidentId,
    after,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the routing incident recorded for this deployment.
     */
    incidentId: string,
    /**
     * Continuation cursor from a previous batch page for the same incident.
     */
    after?: string,
  }): CancelablePromise<ReleaseEventRoutingRetryBatchPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches',
      path: {
        'id': id,
        'incident_id': incidentId,
      },
      query: {
        'after': after,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Save a batch of approved routing recovery retries.
   * Records the full selection in one transaction. The worker checks each attempt independently and waits for backfill capacity when needed. Repeating the same selection with the same key returns the saved batch. Requires deploy access to the publisher and tested subscriber.
   * @returns ReleaseEventRoutingRetryBatch The whole batch is saved. The Location header identifies its status endpoint.
   * @throws ApiError
   */
  public static createReleaseEventRoutingRetryBatch({
    id,
    incidentId,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the routing incident recorded for this deployment.
     */
    incidentId: string,
    requestBody: ReleaseEventRoutingRetryBatchRequest,
  }): CancelablePromise<ReleaseEventRoutingRetryBatch> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches',
      path: {
        'id': id,
        'incident_id': incidentId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Read a saved routing recovery retry batch.
   * Returns an outcome for every submitted item. Requires read access to the publisher and tested subscriber.
   * @returns ReleaseEventRoutingRetryBatch Current batch progress and saved item results.
   * @throws ApiError
   */
  public static getReleaseEventRoutingRetryBatch({
    id,
    incidentId,
    batchId,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the routing incident recorded for this deployment.
     */
    incidentId: string,
    /**
     * ID of a saved routing retry batch for the incident.
     */
    batchId: string,
  }): CancelablePromise<ReleaseEventRoutingRetryBatch> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}',
      path: {
        'id': id,
        'incident_id': incidentId,
        'batch_id': batchId,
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
   * Cancel remaining items in a saved routing recovery retry batch.
   * Cancels pending and capacity-waiting retries and saves the cancelling actor. Already queued retries are counted in the response. Repeating cancellation returns the saved results. Requires deploy access to the publisher and tested subscriber.
   * @returns ReleaseEventRoutingRetryBatch Current batch progress and the saved cancellation, when at least one item was cancelled.
   * @throws ApiError
   */
  public static cancelReleaseEventRoutingRetryBatch({
    id,
    incidentId,
    batchId,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the routing incident recorded for this deployment.
     */
    incidentId: string,
    /**
     * ID of a saved routing retry batch for the incident.
     */
    batchId: string,
  }): CancelablePromise<ReleaseEventRoutingRetryBatch> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/cancel',
      path: {
        'id': id,
        'incident_id': incidentId,
        'batch_id': batchId,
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
   * Replay the failed subscriber invocation for one routing retry batch item.
   * Submit the handler_retry object from the batch result. Gregale verifies the retained receipt and the exact failed or dead-lettered invocation generation. Concurrent requests reuse the same execution replay. Requires deploy access to the publisher and tested subscriber.
   * @returns ReleaseEventRoutingRetryBatch Current batch results, including the linked handler replay alongside the original delivery outcome.
   * @throws ApiError
   */
  public static retryReleaseEventRoutingBatchHandler({
    id,
    incidentId,
    batchId,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the routing incident recorded for this deployment.
     */
    incidentId: string,
    /**
     * ID of a saved routing retry batch for the incident.
     */
    batchId: string,
    requestBody: ReleaseEventRoutingRetryBatchHandlerRequest,
  }): CancelablePromise<ReleaseEventRoutingRetryBatch> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handler',
      path: {
        'id': id,
        'incident_id': incidentId,
        'batch_id': batchId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * List saved handler retry selections for a routing retry batch.
   * Returns up to 20 selections per page, newest first. Requires read access to the publisher and tested subscriber.
   * @returns ReleaseEventRoutingHandlerRetrySelectionPage Selection summaries with progress, final counts when available, and links to exact results.
   * @throws ApiError
   */
  public static listReleaseEventRoutingHandlerRetrySelections({
    id,
    incidentId,
    batchId,
    after,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the routing incident recorded for this deployment.
     */
    incidentId: string,
    /**
     * ID of a saved routing retry batch for the incident.
     */
    batchId: string,
    /**
     * The next_cursor from the previous page for this batch.
     */
    after?: string,
  }): CancelablePromise<ReleaseEventRoutingHandlerRetrySelectionPage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handlers',
      path: {
        'id': id,
        'incident_id': incidentId,
        'batch_id': batchId,
      },
      query: {
        'after': after,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Save a selection of failed subscriber handlers to replay.
   * Submit the handler_retry objects from this batch. Gregale checks each receipt, invocation generation, and authority before replaying it. Requires deploy access to the publisher and tested subscriber.
   * @returns ReleaseEventRoutingHandlerRetrySelection The saved selection and its current per-item results. Reusing the key with the same items returns the same selection.
   * @throws ApiError
   */
  public static createReleaseEventRoutingHandlerRetrySelection({
    id,
    incidentId,
    batchId,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the routing incident recorded for this deployment.
     */
    incidentId: string,
    /**
     * ID of a saved routing retry batch for the incident.
     */
    batchId: string,
    requestBody: ReleaseEventRoutingHandlerRetrySelectionRequest,
  }): CancelablePromise<ReleaseEventRoutingHandlerRetrySelection> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handlers',
      path: {
        'id': id,
        'incident_id': incidentId,
        'batch_id': batchId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Read the saved results for a selection of handler retries.
   * Requires read access to the publisher and tested subscriber.
   * @returns ReleaseEventRoutingHandlerRetrySelection The saved selection and its current per-item results.
   * @throws ApiError
   */
  public static getReleaseEventRoutingHandlerRetrySelection({
    id,
    incidentId,
    batchId,
    selectionId,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the routing incident recorded for this deployment.
     */
    incidentId: string,
    /**
     * ID of a saved routing retry batch for the incident.
     */
    batchId: string,
    /**
     * ID of the handler replay selection within the batch.
     */
    selectionId: string,
  }): CancelablePromise<ReleaseEventRoutingHandlerRetrySelection> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handlers/{selection_id}',
      path: {
        'id': id,
        'incident_id': incidentId,
        'batch_id': batchId,
        'selection_id': selectionId,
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
   * Preview follow-up retries from a saved handler selection.
   * Shows the serving subscriber release, eligible failed or dead-lettered replays, and a reason for each ineligible item. Requires read access to the publisher and subscriber.
   * @returns ReleaseEventRoutingHandlerFollowupPreview Follow-up retry preview.
   * @throws ApiError
   */
  public static previewReleaseEventRoutingHandlerFollowup({
    id,
    incidentId,
    batchId,
    selectionId,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the routing incident recorded for this deployment.
     */
    incidentId: string,
    /**
     * ID of a saved routing retry batch for the incident.
     */
    batchId: string,
    /**
     * ID of the handler replay selection within the batch.
     */
    selectionId: string,
  }): CancelablePromise<ReleaseEventRoutingHandlerFollowupPreview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handlers/{selection_id}/follow-up',
      path: {
        'id': id,
        'incident_id': incidentId,
        'batch_id': batchId,
        'selection_id': selectionId,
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
   * Save a follow-up selection for previewed failed replays.
   * Requires deploy access to both apps. The worker rechecks the receipt, replay identity, and reviewed subscriber release before queueing each item. Reuse the same request key and inputs after an uncertain response.
   * @returns ReleaseEventRoutingHandlerRetrySelection Saved follow-up selection.
   * @throws ApiError
   */
  public static createReleaseEventRoutingHandlerFollowup({
    id,
    incidentId,
    batchId,
    selectionId,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the routing incident recorded for this deployment.
     */
    incidentId: string,
    /**
     * ID of a saved routing retry batch for the incident.
     */
    batchId: string,
    /**
     * ID of the handler replay selection within the batch.
     */
    selectionId: string,
    requestBody: ReleaseEventRoutingHandlerFollowupRequest,
  }): CancelablePromise<ReleaseEventRoutingHandlerRetrySelection> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handlers/{selection_id}/follow-up',
      path: {
        'id': id,
        'incident_id': incidentId,
        'batch_id': batchId,
        'selection_id': selectionId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Cancel pending and waiting handler retries in a saved selection.
   * Requires deploy access to the publisher and tested subscriber. The first cancellation that stops work records the actor and time. Repeated requests return the saved result.
   * @returns ReleaseEventRoutingHandlerRetrySelection The selection with cancelled items and any replays that were already linked.
   * @throws ApiError
   */
  public static cancelReleaseEventRoutingHandlerRetrySelection({
    id,
    incidentId,
    batchId,
    selectionId,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the routing incident recorded for this deployment.
     */
    incidentId: string,
    /**
     * ID of a saved routing retry batch for the incident.
     */
    batchId: string,
    /**
     * ID of the handler replay selection within the batch.
     */
    selectionId: string,
  }): CancelablePromise<ReleaseEventRoutingHandlerRetrySelection> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handlers/{selection_id}/cancel',
      path: {
        'id': id,
        'incident_id': incidentId,
        'batch_id': batchId,
        'selection_id': selectionId,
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
   * Recheck delivery evidence for one routing incident receipt.
   * Reads the retained receipt scoped to the incident publisher and window. A currently eligible receipt can return a selection for separate approval. Requires read access to the publisher and tested subscriber.
   * @returns ReleaseEventRoutingReceiptEvidence Current delivery evidence for the receipt.
   * @throws ApiError
   */
  public static recheckReleaseEventRoutingReceipt({
    id,
    incidentId,
    source,
    eventId,
    expectedAcceptedAt,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the routing incident recorded for this deployment.
     */
    incidentId: string,
    /**
     * Source of the original accepted event.
     */
    source: string,
    /**
     * ID the publisher assigned to the original event.
     */
    eventId: string,
    /**
     * Acceptance timestamp from the previously reviewed receipt.
     */
    expectedAcceptedAt?: string,
  }): CancelablePromise<ReleaseEventRoutingReceiptEvidence> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/receipt',
      path: {
        'id': id,
        'incident_id': incidentId,
      },
      query: {
        'source': source,
        'event_id': eventId,
        'expected_accepted_at': expectedAcceptedAt,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Watch one unresolved receipt in a restored routing incident.
   * Tracks the exact receipt acceptance until delivery is verified, recovery becomes eligible, or the receipt expires or becomes unavailable. Repeating the request returns the existing watch. Requires deploy access to the publisher and tested subscriber apps.
   * @returns ReleaseEventRoutingReceiptWatch The persisted watch and its latest recorded state.
   * @throws ApiError
   */
  public static startReleaseEventRoutingReceiptWatch({
    id,
    incidentId,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the routing incident recorded for this deployment.
     */
    incidentId: string,
    requestBody: ReleaseEventRoutingReceiptWatchRequest,
  }): CancelablePromise<ReleaseEventRoutingReceiptWatch> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/receipt-watches',
      path: {
        'id': id,
        'incident_id': incidentId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Recheck the exact receipt from an eligible routing watch.
   * Reads current evidence using the original receipt identity stored by the watch. An approved backfill returns its exact item and available handler evidence. An eligible receipt awaiting approval returns a one-receipt selection. Requires read access to the publisher and tested subscriber apps.
   * @returns ReleaseEventRoutingReceiptEvidence Current evidence for the watched receipt.
   * @throws ApiError
   */
  public static reviewReleaseEventRoutingReceiptWatch({
    id,
    incidentId,
    watchId,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the routing incident recorded for this deployment.
     */
    incidentId: string,
    /**
     * ID of the saved watch for the unresolved receipt.
     */
    watchId: string,
  }): CancelablePromise<ReleaseEventRoutingReceiptEvidence> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/receipt-watches/{watch_id}/review',
      path: {
        'id': id,
        'incident_id': incidentId,
        'watch_id': watchId,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Read the candidate's isolated event handler check.
   * @returns ReleaseEventHandlerCheck Release and fixture revision evidence with individual fixture outcomes.
   * @throws ApiError
   */
  public static getReleaseEventHandlerCheck({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<ReleaseEventHandlerCheck> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/event-handler-check',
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
   * Start declared fixtures on the staged release in a contained app.
   * Repeated starts return the existing check for this deployment. Promotion requires a passing check for the same artifact.
   * @returns ReleaseEventHandlerCheck The check already exists for this deployment.
   * @throws ApiError
   */
  public static startReleaseEventHandlerCheck({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<ReleaseEventHandlerCheck> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/event-handler-check',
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Preview missed deliveries from a rolled-back release.
   * Scans retained receipts accepted between recorded subscription cutover and rollback. The predecessor's subscription set must still be serving.
   * @returns ReleaseEventRecoveryPreview Confirmed receipts, skipped counts, and a selection for this page.
   * @throws ApiError
   */
  public static previewReleaseEventRecovery({
    id,
    subscriptionId,
    after,
    limit = 50,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * Restored subscription to check. When one is eligible it is selected automatically.
     */
    subscriptionId?: string,
    /**
     * Continuation cursor for the same window and subscription revision.
     */
    after?: string,
    /**
     * Maximum number of retained event receipts examined on this page.
     */
    limit?: number,
  }): CancelablePromise<ReleaseEventRecoveryPreview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/event-recovery',
      path: {
        'id': id,
      },
      query: {
        'subscription_id': subscriptionId,
        'after': after,
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Approve a selected set of receipts for release recovery.
   * Creates an ordinary event backfill for the approved receipts after rechecking the rollback, subscription, existing deliveries and age limits.
   * @returns EventReplayBackfillJobResponse Backfill queued.
   * @throws ApiError
   */
  public static applyReleaseEventRecovery({
    id,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody: ReleaseEventRecoveryRequest,
  }): CancelablePromise<EventReplayBackfillJobResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/event-recovery',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Preview confirmed terminal handler failures from a rolled-back release.
   * Reads retained original deliveries with terminal attempts attributed to the watched release. The verified rollback must still serve the exact restored release window.
   * @returns ReleaseEventExecutionRecoveryPreview Confirmed failed executions and an approval selection for this page.
   * @throws ApiError
   */
  public static previewReleaseEventExecutionRecovery({
    id,
    after,
    limit = 50,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * Continuation cursor for the same release window.
     */
    after?: string,
    /**
     * Maximum number of terminal handler failures examined on this page.
     */
    limit?: number,
  }): CancelablePromise<ReleaseEventExecutionRecoveryPreview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/event-recovery/executions',
      path: {
        'id': id,
      },
      query: {
        'after': after,
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Approve replay of selected confirmed terminal handler failures.
   * Creates a durable execution recovery job after rechecking proof and the restored release. Repeated approval of the same selection returns the same retained job.
   * @returns EventRecoveryJob Execution recovery job queued.
   * @throws ApiError
   */
  public static applyReleaseEventExecutionRecovery({
    id,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody: {
      selection: string;
    },
  }): CancelablePromise<EventRecoveryJob> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/event-recovery/executions',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Show the individual outcomes of an approved release handler recovery.
   * @returns EventRecoveryItems Retained delivery and execution outcomes for the requested release recovery job.
   * @throws ApiError
   */
  public static listReleaseEventExecutionRecoveryItems({
    id,
    jobId,
    after,
    limit,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the approved execution recovery job for this rollback.
     */
    jobId: string,
    /**
     * Return items after this position.
     */
    after?: number,
    /**
     * Maximum number of saved execution replay items returned on this page.
     */
    limit?: number,
  }): CancelablePromise<EventRecoveryItems> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/event-recovery/executions/{jobID}/items',
      path: {
        'id': id,
        'jobID': jobId,
      },
      query: {
        'after': after,
        'limit': limit,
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
   * Show a release's schedule.
   * The release's newest schedule: pending, or how it ended. 404 `scheduled_release_not_found` when the release was never scheduled.
   * @returns ScheduledRelease The schedule.
   * @throws ApiError
   */
  public static getDeploymentSchedule({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<ScheduledRelease> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/schedule',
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
   * Schedule, or move, the start of a release waiting without traffic.
   * The release must be live without traffic and without a canary ladder, or still building to go live without traffic; otherwise 409 `release_not_parked`. A release_at that has passed starts it on the API's next pass. Freezes active at release_at refuse the schedule with 409 `release_frozen` unless override_freeze gives a reason. An app that requires approvals needs a canary: 409 `release_approval_canary_required`. An app's earlier pending schedule is cancelled.
   * @returns ScheduledRelease The pending schedule.
   * @throws ApiError
   */
  public static scheduleDeployment({
    id,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody: ScheduleReleaseRequest,
  }): CancelablePromise<ScheduledRelease> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/deployments/{id}/schedule',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Cancel a release's pending schedule.
   * The release stays live without traffic. 404 `scheduled_release_not_found` when it has no pending schedule.
   * @returns ScheduledRelease The cancelled schedule.
   * @throws ApiError
   */
  public static cancelDeploymentSchedule({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<ScheduledRelease> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/deployments/{id}/schedule',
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
   * Advance one persisted canary stage.
   * Atomically advances the deployment's canary ladder by one stage.
   * The caller supplies the canary_step it observed; APID resolves the
   * next percentage from the deployment's persisted preset and rejects
   * stale workers with `409 canary_step_conflict`. The state transition,
   * sibling traffic rebalance, terminal promotion, and deployment audit
   * row are committed together. Pro/Scale only — Free/Hobby are rejected
   * at 403 `plan_traffic_split_not_allowed`.
   * Enforced route gates require complete, current, satisfied evidence for
   * this candidate under policy, intent and capture locks. Missing or stale
   * evidence durably requests a fresh check without increasing traffic.
   * A blocked route gate returns 409 `route_gate_blocked` with reason codes in detail.
   * An opt-in profiling gate returns 409 `profile_gate_blocked` while evidence
   * is collecting, regressed or timed out with hold configured. Customer
   * overrides require a current profile policy revision and bounded reason;
   * other rollout gates still apply. Worker-only opt-in profiling rollback
   * atomically aborts the candidate and restores the exact stable predecessor
   * after lease, stage, policy, evidence and binding checks.
   * A saved event loss policy can hold the final production stage with
   * HTTP 409 and retained-event evidence in `event_loss_promotion`.
   *
   * A cache recovery choice applies to the exact hold_id from this release.
   * It returns 202 without moving traffic. Regular refresh is applied only
   * when Safe Deploy can advance the same release through its usual checks.
   *
   * @returns CanaryAdvanceResponse The atomically advanced deployment and audit row id.
   * @returns any Cache recovery recorded for this release at its current traffic split.
   * @throws ApiError
   */
  public static advanceDeploymentCanary({
    id,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody: AdvanceCanaryRequest,
  }): CancelablePromise<CanaryAdvanceResponse | {
    deployment: DeploymentResponse;
  }> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/canary/advance',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Plan tier gate tripped (Hobby / Free).`,
        404: `code: not_found`,
        409: `Stale canary step, invalid rollout state, changed or pending cache hold, traffic sum conflict or a blocked rollout gate.`,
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
   * Stream build logs (SSE).
   * Server-Sent Events stream of build logs. `follow=1` holds the
   * connection open until the build completes.
   *
   * the stream also publishes one `event: stage` frame
   * per named pipeline stage the customer's deploy passes
   * through. The frame shape is:
   *
   * event: stage
   * data: {"name":"<StageName>","started_at":"<RFC3339Nano>","duration_ms":<int64>,"status":"in_progress"|"completed"|"failed"[,"reason":"<string>"]}
   *
   * `name` is one of the closed 6-stage vocabulary:
   * `source_download`, `dependency_restore`, `image_build`,
   * `security_scan`, `snapshot_prepare`, `readiness`. The CLI
   * renders the stream as a live ticker on a TTY (ANSI cursor-up
   * redraw) with a static one-line-per-frame fallback when
   * stdout is not a TTY / `--json` is set / `NO_COLOR` is
   * non-empty. Customers wiring their own consumer should treat
   * the frame as additive — the existing `event: log` /
   * `event: status` / `event: end` shapes are unchanged.
   *
   * @returns any A text/event-stream of build log entries, terminated by an empty SSE frame when the build finishes.
   * Snapshots requested with build_id include the verified UUID in the X-Gregale-Build-ID response header.
   *
   * @throws ApiError
   */
  public static streamDeploymentLogs({
    id,
    beforeSeq,
    limit,
    follow = 0,
    buildId,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * Stream cursor — return only log entries with seq strictly less than this value.
     */
    beforeSeq?: number,
    /**
     * Maximum number of log entries to return in the initial burst before streaming.
     */
    limit?: number,
    /**
     * If 1, hold the connection open and stream new build log entries as they arrive.
     */
    follow?: 0 | 1,
    /**
     * Read a finite snapshot for the exact build. Requires follow=0 or omitted. The deployment's retained logs must belong to a single build.
     */
    buildId?: string,
  }): CancelablePromise<any> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/logs',
      path: {
        'id': id,
      },
      query: {
        'before_seq': beforeSeq,
        'limit': limit,
        'follow': follow,
        'build_id': buildId,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List deployment audit timeline.
   * Returns the deployment_audit rows for one deployment in
   * reverse-chronological order (E.2 + production-leveling Stream A).
   *
   * The wire surface is a paginated JSON list
   * (ListDeploymentAuditResponse); for the SSE-streaming
   * variant of the build log itself see
   * `/v1/deployments/{id}/logs`.
   *
   * IDOR posture: the handler resolves the deployment ID
   * and its app and checks the account BEFORE returning rows. A
   * cross-account probe returns 404 (no
   * account-existence leak).
   *
   * Limit defaults to 50, clamped to [1, 500]; the
   * server-applied limit is echoed back in the response so
   * a paging consumer can distinguish "limit was clamped"
   * from "no more rows" (both yield Items of length <
   * limit).
   *
   * @returns ListDeploymentAuditResponse Paginated deployment_audit rows in reverse-chronological order.
   * @throws ApiError
   */
  public static listDeploymentAudit({
    id,
    limit = 50,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * Maximum number of audit rows to return. Clamped to [1, 500]; the server-applied limit is echoed back in the response.
     */
    limit?: number,
  }): CancelablePromise<ListDeploymentAuditResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/audit',
      path: {
        'id': id,
      },
      query: {
        'limit': limit,
      },
      errors: {
        401: `code: unauthorized`,
        404: `Deployment row missing or cross-account probe (no account-existence leak).`,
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
   * Read a deployment's conditions.
   * Preview (resource-conditions capability). The deployment's Ready,
   * Progressing and RolledOut conditions, mapped from
   * the response GET /v1/deployments/{id} returns and never stored.
   * Failed, cancelled and superseded deployments report terminal
   * conditions. Cache-Control no-store.
   *
   * @returns ResourceStatus The deployment's conditions.
   * @returns Problem Missing sign-in, read scope or MFA, a deployment this account does not own, the capability turned off, or the rate limit.
   * @throws ApiError
   */
  public static getDeploymentStatus({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<ResourceStatus | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/status',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Get per-deploy grype scan.
   * Returns the per-deploy grype CVE scan payload. The scan runs on the per-app layer ext4 in the image service's
   * deploy-complete path (after `SetDeploymentRootfs`, before the
   * pending→snapshotting transition) and lands on the
   * `deployments` row.
   *
   * Status field is the closed enum:
   * - `complete` — full payload (SeverityCounts + Vulnerabilities).
   * - `failed` — payload carries `error` only; SeverityCounts is
   * all-zero, Vulnerabilities is nil. Rendered as the
   * "scan failed" chip on the dashboard.
   * - `skipped` — pre-feature backfill row
   * (rows created before scanning existed are stamped
   * `scan_status='skipped'`). Payload carries the reason sentinel.
   *
   * A 404 is returned when:
   * - the deployment row does not exist,
   * - the deployment belongs to a different account (IDOR-safe;
   * no account-existence leak),
   * - no scan has run yet (the deploy is still mid-pipeline or
   * the row predates entirely).
   *
   * @returns ScanResult The typed scan payload. The shape mirrors the `deployments.scan_result` jsonb column (with the Status re-pinned from the authoritative `scan_status` column).
   * @throws ApiError
   */
  public static getDeploymentScan({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<ScanResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/scan',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `Deployment row missing, cross-account probe, or scan has not run yet.`,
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
   * Get per-deploy image-layer secret scan.
   * Returns the per-deploy secret-scan audit row. The scan runs on the per-app ext4 in the image service's
   * deploy-complete path (after `SetDeploymentRootfs`, before
   * the pending→snapshotting transition) using the same
   * secret-scan engine the API source-tree rejection
   * path uses — same patterns, same providers, same Severity
   * table, same snippet policy.
   *
   * Status field is the closed enum:
   * - `complete` — image layer walked clean; `findings=[]`.
   * Stamped on every scan (clean OR hit) so the dashboard
   * renders the audit row immediately after the build.
   * - `complete_with_redactions` — at least one finding
   * landed in the audit row; `error_code =
   * 'image_secret_detected'` on the deployment. The
   * deploy's pending→snapshotting transition does NOT
   * fire.
   *
   * A 404 is returned when:
   * - the deployment row does not exist,
   * - the deployment belongs to a different account
   * (IDOR-safe; no account-existence leak),
   * - no scan has run yet (the deploy is still
   * mid-pipeline or the row predates entirely).
   *
   * Each finding carries a `layer` label that attributes the
   * finding to the per-walk source (`app` for the main image,
   * `sidecar-<slug>` for each sidecar). Older rows
   * (rejected source-tree bytes via the v2 422 path) carry
   * `layer` empty or absent.
   *
   * @returns SecretScanResult The typed secret-scan payload. Shape mirrors the `deployments.secret_findings` jsonb column.
   * @throws ApiError
   */
  public static getDeploymentSecretScan({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<SecretScanResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/secret-scan',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `Deployment row missing, cross-account probe, or secret scan has not been stamped for this deploy yet (older rows return 404 because the \`secret_findings\` jsonb has never been written).`,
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
   * Inspect immutable runtime base identity.
   * Read-only artifact evidence for Gregale-managed function runtimes.
   * Older artifacts return unknown rather than inferring their base from builder
   * provenance. Published candidates are limited to the same family and architecture,
   * at most 50 newest publications. Publication does not establish upgrade compatibility.
   * No VM is booted and no deployment, traffic or environment setting is changed.
   *
   * @returns DeploymentRuntimeResponse Current binding and published candidates.
   * @throws ApiError
   */
  public static getDeploymentRuntime({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<DeploymentRuntimeResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/runtime',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        503: `Runtime evidence is temporarily unavailable.`,
      },
    });
  }
  /**
   * Preview a runtime base change without applying it.
   * Compares exact published component identities. This planning-only
   * response cannot authorize an update. Runtime family changes, architecture changes
   * and unknown current provenance block the plan. Same-family changes still require
   * native qualification, a rebuilt candidate, fresh readiness and guarded rollout.
   * Execution is unavailable; publication order does not prove a newer interpreter
   * patch or a compatible update. Existing health history is advisory evidence.
   *
   * @returns RuntimeUpgradePreviewResponse Read-only component comparison and required steps.
   * @throws ApiError
   */
  public static previewRuntimeUpgrade({
    id,
    target,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * Exact published runtime release identity to compare.
     */
    target: string,
  }): CancelablePromise<RuntimeUpgradePreviewResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/runtime/upgrade-preview',
      path: {
        'id': id,
      },
      query: {
        'target': target,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        503: `The runtime preview could not read its evidence.`,
      },
    });
  }
  /**
   * Get per-deploy closed-stage summary.
   * Returns the closed 6-stage summary for a deployment. Companion
   * to `/v1/deployments/{id}/logs` (which streams `event: stage`
   * frames during a live deploy) and `/v1/deployments/{id}` (which
   * returns the typed deployment row). This endpoint serves the
   * post-stream summary use case — `gregale deploys show <id>` and
   * the future dashboard widget.
   *
   * The body is the same JSON shape already stored on
   * `deployments.stage_state`. The
   * handler does NOT add a typed DTO — the column's jsonb IS the
   * wire. The closed vocabulary (`source_download` /
   * `dependency_restore` / `image_build` / `security_scan` /
   * `snapshot_prepare` / `readiness`) is enforced at the
   * database layer by `deployments_stage_state_current_check`,
   * so a malformed row would never reach the wire. The
   * `current` field is the stage the deploy is in right now
   * (empty once the deployment is live, failed or cancelled);
   * `history` lists the closed rows in transition order
   * (oldest → newest), each carrying server-measured
   * `duration_ms` so the CLI / dashboard don't have to trust
   * a 2s-tick reconstruction.
   *
   * A 404 is returned when:
   * - the deployment row does not exist,
   * - the deployment belongs to a different account (IDOR-safe;
   * no account-existence leak).
   *
   * @returns DeploymentStageState The deployment's stored `stage_state` document, served verbatim.
   * @throws ApiError
   */
  public static getDeploymentStages({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<DeploymentStageState> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/stages',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `Deployment row missing or cross-account probe (IDOR-safe; never 403).`,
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
   * Schedule another recovery attempt for an active MCP compatibility hold.
   * Requires deployment write scope and MFA policy. Returns 202 when recovery is already due or a new retry is scheduled. An active lease is preserved and schedules a follow-up. The worker repeats compatibility, readiness, smoke and lifecycle checks; this action does not grant a migration override.
   * @returns DeploymentResponse Current deployment status after scheduling; promotion remains asynchronous.
   * @throws ApiError
   */
  public static retryDeploymentMcpTaskHold({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<DeploymentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/mcp-task-hold/retry',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `Deployment write scope or MFA is missing.`,
        404: `No deployment owned by this account.`,
        409: `The candidate has no active queued hold or is no longer eligible.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        500: `Recovery scheduling or status refresh failed.`,
      },
    });
  }
  /**
   * Retry a failed deployment from a named stage (production-ready follow-on C2).
   * A
   * deployment that fails partway is restorable via
   * `POST /v1/deployments/{id}/retry` with a `from_stage` field.
   * The deployment row is duplicated (NOT mutated); the new
   * row carries a fresh `stage_state.current` and a fresh
   * `stage_state.history` so the dashboard's stage-progression
   * timeline (and the CLI's `gregale deploys show <id>` summary)
   * reflects the retry as a separate event.
   *
   * The closed-6 vocabulary mirrors `state.AllStageNames`; the API rejects unknown values with 400.
   * Empty strings are rejected for the same reason.
   *
   * Auth chain mirrors `POST /v1/apps/{slug}/deployments`:
   * `authLimited → requireMFA → requireScope(ScopesDeployWriteSurface)`.
   * Returns 202 Accepted with the new deployment row (same
   * shape as `POST /v1/apps/{slug}/deployments`).
   *
   * @returns DeploymentResponse The new deployment row (same shape as a fresh deploy).
   * @throws ApiError
   */
  public static retryDeployment({
    id,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody: RetryDeploymentRequest,
  }): CancelablePromise<DeploymentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/deployments/{id}/retry',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `\`400 Bad Request\` — \`from_stage\` is empty or
        not in the closed-6 vocabulary.
        `,
        401: `code: unauthorized`,
        403: `\`403 Forbidden\` — the caller's MFA factor or scope
        does not satisfy the deploy-write surface.
        `,
        404: `Retry requested on a missing or cross-account deployment (IDOR-safe; never 403).`,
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
   * Get per-deployment preview URL.
   * Returns the per-deployment preview URL shape
   * `deploy-{N}-{slug}.gregale.dev` that the cert allowlist will
   * mint under for a single deployment.
   * `N` is the per-app 1-based ordinal of the deployment row,
   * resolved from state.DeploymentOrdinal — the order is
   * stable so a previously-issued URL doesn't silently rot when
   * a later deploy lands.
   *
   * The `alive` field is the same predicate the cert allowlist
   * consults (state.Deployment.DeploymentPreviewActive):
   * `true` iff the deployment's status is in
   * `{pending, building, imaging, snapshotting, live}`. When
   * `alive=false` the handler returns 200 with `host=""` and
   * `url=""` so the dashboard renders a "preview closed" chip
   * without round-tripping again. When the per-deployment
   * preview zone is disabled (`wire.DeployWildcardSuffix == ""`)
   * the handler returns the same 200 + Alive=false shape so
   * envelopes stay stable across environments.
   *
   * A 404 is returned when:
   * - the deployment row does not exist,
   * - the deployment belongs to a different account
   * (IDOR-safe; no account-existence leak).
   *
   * @returns DeploymentPreviewURL The resolved per-deployment preview URL.
   * @throws ApiError
   */
  public static getDeploymentUrl({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<DeploymentPreviewURL> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/{id}/url',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `Deployment row missing or cross-account probe on the preview URL seam (IDOR-safe; never 403).`,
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
   * List builds (operator view).
   * Returns every build the authenticated account owns, ordered
   * started_at DESC (nulls last — queued builds stay at the
   * bottom of the first page). Optional ?app=<slug> narrows to
   * one app; optional ?status=<s> filters to the 4-value status
   * enum (queued|running|succeeded|failed; omit for any status).
   * Cursor pagination via ?before=<opaque token>; limit defaults
   * to 50, capped at 200.
   *
   * The response shape mirrors /v1/deployments: items + a
   * next_before cursor (empty when end of list). The cursor is
   * the opaque tuple `<rfc3339nano>|<id_hex>` of the LAST row
   * on this page — server-emitted, round-tripped verbatim. The
   * id tiebreaker makes the keyset deterministic for queued
   * tails (started_at IS NULL) and for sub-second collisions
   * on started_at.
   *
   * BuildResponse.started_at (the per-row wire field) is
   * RFC3339 (whole-second) for backward compatibility with
   * `GET /v1/builds/{id}`. The cursor's started_at segment is
   * RFC3339Nano (sub-second preserved) so the keyset
   * sub-second clause is reachable on rows whose started_at
   * falls in the same wall-clock second. The two are
   * deliberately different and the cursor's higher precision
   * is intentional.
   *
   * @returns BuildListResponse A page of builds (ordered started_at DESC, nulls last).
   * @throws ApiError
   */
  public static getBuilds({
    app,
    status,
    before,
    limit = 50,
  }: {
    /**
     * Filter to a single app slug. Cross-account slug renders 404.
     */
    app?: string,
    /**
     * Filter to a single status. Omit for any status.
     */
    status?: 'queued' | 'running' | 'succeeded' | 'failed',
    /**
     * Opaque cursor token from a previous response's `next_before`. Format: `<rfc3339nano>|<id_hex>` (pipe-separated). Empty started_at segment encodes a queued-tail cursor (the `<id_hex>` part alone). Round-trip verbatim — do NOT re-parse or re-encode.
     */
    before?: string,
    /**
     * Page size (default 50, capped at 200).
     */
    limit?: number,
  }): CancelablePromise<BuildListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/builds',
      query: {
        'app': app,
        'status': status,
        'before': before,
        'limit': limit,
      },
      errors: {
        400: `\`400 Bad Request\` — bad cursor (not RFC3339), bad status
        filter (not one of queued|running|succeeded|failed), or
        bad limit (non-numeric / out of range). Stable code
        \`validation_failed\`.
        `,
        401: `code: unauthorized`,
        404: `\`404 Not Found\` — only raised when ?app=<slug> is set
        and the slug is unknown OR belongs to another account
        (uniform 404 so cross-account probes can't enumerate).
        Stable code \`app_not_found\`.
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
   * Get build status.
   * Returns the lifecycle row for a build id — current status,
   * enqueued/started/finished timestamps, failure_class (when
   * status='failed'), and a server-computed duration_seconds
   * (only set when both started_at and finished_at are
   * populated). Companion to /v1/builds/{id}/provenance (post-
   * mortem export) and /v1/builds/{id}/sbom (post-mortem
   * blob); this one is the LIFECYCLE surface CI scripts call
   * to fail-fast on build error without scraping SSE.
   *
   * The status enum is `queued|running|succeeded|failed` (the
   * builds_status_check CHECK constraint; no 'cancelled' value).
   * failure_class, when present, is one of `oom|timeout|
   * user_error|infra` (the builds_failure_class_check CHECK
   * constraint). error_message is intentionally NOT in the
   * response — it lives on deployments; call GET
   * /v1/deployments/{id} for the per-failure string.
   *
   * @returns BuildResponse Build lifecycle row.
   * @throws ApiError
   */
  public static getBuild({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<BuildResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/builds/{id}',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `\`404 Not Found\` — the build id does not exist OR
        belongs to another account. Stable code
        \`build_not_found\`. The 404 surface is uniform so
        cross-account probes can't enumerate.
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
   * Get build provenance.
   * Returns the `build_provenance` row for a single build.
   * Each successful build produces exactly one provenance row
   * (the build service's populator runs at the `markSucceeded` sites); the
   * row is the customer-visible "what ran?" record: buildkit /
   * railpack version, base / runner digests, source URL + commit
   * SHA, plan, builder node ID, and the build's started_at /
   * finished_at timestamps.
   *
   * A 404 with `code=build_provenance_not_found` is returned when
   * the build exists but no provenance row landed (the populator
   * logs a WARN inside the build service on a failed INSERT — the build
   * itself still succeeded). A 404 with `code=not_found` is
   * returned when no build row matches the id, or when the
   * build's owning app belongs to a different account.
   *
   * @returns BuildProvenanceResponse The build provenance row, with every field populated. Empty strings indicate a column the populator hasn't filled yet (the schema half of is in this PR; cosign / SBOM populate the rest).
   * @throws ApiError
   */
  public static getBuildProvenance({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<BuildProvenanceResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/builds/{id}/provenance',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `Either the build row is missing, OR the build exists but the populator INSERT failed (code=build_provenance_not_found).`,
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
   * Get build SBOM (CycloneDX JSON).
   * Streams the CycloneDX 1.5 SBOM JSON generated by the image service's
   * post-build syft pass. The body is the raw SBOM
   * document; the response content-type is
   * `application/vnd.cyclonedx+json` so external tooling
   * (cyclonedx-cli validate, jq with `@cyclonedx-json`, Grype's
   * `--from-file=cyclonedx-json`) can dispatch on header alone.
   *
   * Three failure modes, each with its own code so the SDK and
   * `faas build sbom <id>` can branch:
   *
   * - `404 not_found` — the build id does not exist, OR the build
   * belongs to another account (the handler returns the same
   * surface on both so account-existence isn't probeable).
   * - `503 build_sbom_unavailable` — the build row exists for this
   * account but the image service's syft populator did not persist a
   * CycloneDX document (pre-PR build, or best-effort WARN).
   * The CLI prints "no SBOM for this build" and exits 1; the
   * operator's job is to re-deploy the image service with active.
   * - `503 capacity_unavailable` — the SBOM exists but the file
   * was unreadable from disk (storage backend returned a
   * transient error). The customer retries once.
   *
   * @returns any The CycloneDX SBOM JSON document, served verbatim from the storage backend.
   * @throws ApiError
   */
  public static getBuildSbom({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<Record<string, any>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/builds/{id}/sbom',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `Either the build row is missing, OR the build exists but belongs to a different account (code=not_found on every negative path so account-existence isn't probeable).`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `The SBOM populator has not produced an artefact for this build (code=build_sbom_unavailable), or the storage backend failed (code=capacity_unavailable).`,
      },
    });
  }
  /**
   * Read deployment response-check compatibility before deploying.
   * Requires deployment-write access. This read-only preflight does not require
   * MFA, resolve an app, allocate capacity, create work, or contact a guest.
   * Queries the configured gateway control listener with a three-second bound
   * and returns protocol support and forwarding configuration. An unavailable
   * gateway is reported in a 200 response with available=false and a stable
   * unavailable_reason: gateway_unsupported, gateway_unconfigured, or
   * gateway_unavailable. Account credentials and internal addresses are not
   * forwarded or returned. A successful preflight is not a capacity or future
   * availability guarantee. Responses use Cache-Control: no-store.
   *
   * @returns DeploymentResponseCheckCapabilities Current API/gateway compatibility; never cached.
   * @throws ApiError
   */
  public static getDeploymentResponseCheckCapabilities(): CancelablePromise<DeploymentResponseCheckCapabilities> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/deployments/response-check/capabilities',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
   * Check one GET against an owned deployment.
   * Requires deployment-write access and MFA. Pins a live deployment, app UUID
   * and runtime scope; named scopes also require project and environment UUIDs.
   * Gatewayd may wake that exact deployment through existing scheduler admission.
   * Sends one GET without forwarding API credentials, cookies, arbitrary headers
   * or a request body. Does not follow redirects or use public response caches.
   * Returns the actual application HTTP status, selected identities and a bounded
   * UTF-8 response preview. A 200 API envelope includes application failures; only
   * the inner HTTP status describes the workload response. This is owner access,
   * not proof of public routing or customer authentication. Application-owned
   * authentication is preserved. Rechecks target identity after forwarding.
   * Timeout is 20 seconds, path limit 2048 bytes, preview limit 4096 bytes.
   * Response content and path queries are ephemeral. Responses are not cached.
   *
   * @returns DeploymentResponseCheckResult Ephemeral HTTP response evidence; Cache-Control no-store.
   * @throws ApiError
   */
  public static checkDeploymentResponse({
    slug,
    deployment,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Exact accepted deployment UUID; revisions and aliases are not accepted.
     */
    deployment: string,
    requestBody: DeploymentResponseCheckRequest,
  }): CancelablePromise<DeploymentResponseCheckResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployments/{deployment}/response-check',
      path: {
        'slug': slug,
        'deployment': deployment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The deployment or catalog lifetime no longer matches the requested target.`,
        413: `The control request exceeds the 64 KiB envelope limit.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `The selected deployment could not be reached or evidence was unavailable.`,
      },
    });
  }
  /**
   * List recent sandbox release comparisons and previous eligible baselines.
   * The candidate comes from the deployment path. Baselines are retained releases of the same application, most recent first.
   * @returns APISandboxComparisonsResponse Comparison data.
   * @returns Problem The sandbox operation returned an HTTP problem.
   * @throws ApiError
   */
  public static listApiSandboxComparisons({
    slug,
    deployment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the release selected as the sandbox source.
     */
    deployment: string,
  }): CancelablePromise<APISandboxComparisonsResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployments/{deployment}/api-sandbox-comparisons',
      path: {
        'slug': slug,
        'deployment': deployment,
      },
    });
  }
  /**
   * Read the current comparison verdict and its two run receipts.
   * Poll until verdict is passed, regression, or inconclusive. Both receipts use the same saved scenario revision.
   * @returns APISandboxComparisonReport The selected comparison and its two run receipts.
   * @returns Problem The sandbox operation returned an HTTP problem.
   * @throws ApiError
   */
  public static getApiSandboxComparison({
    slug,
    deployment,
    comparison,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the release selected as the sandbox source.
     */
    deployment: string,
    /**
     * UUID of the retained sandbox comparison.
     */
    comparison: string,
  }): CancelablePromise<APISandboxComparisonReport | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployments/{deployment}/api-sandbox-comparisons/{comparison}',
      path: {
        'slug': slug,
        'deployment': deployment,
        'comparison': comparison,
      },
    });
  }
  /**
   * Run the same saved sandbox scenario on two retained releases.
   * The candidate comes from the deployment path. Choose a different retained baseline from the same application and use a current app library or candidate scenario revision. Reuse the comparison UUID with the same inputs to retry.
   * @returns APISandboxComparisonReport An identical comparison request already exists.
   * @returns Problem The sandbox operation returned an HTTP problem.
   * @throws ApiError
   */
  public static createApiSandboxComparison({
    slug,
    deployment,
    comparison,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the release selected as the sandbox source.
     */
    deployment: string,
    /**
     * UUID of the retained sandbox comparison.
     */
    comparison: string,
    requestBody: APISandboxComparisonRequest,
  }): CancelablePromise<APISandboxComparisonReport | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/deployments/{deployment}/api-sandbox-comparisons/{comparison}',
      path: {
        'slug': slug,
        'deployment': deployment,
        'comparison': comparison,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * List the 25 most recent scenario runs for a release.
   * @returns APISandboxRunsResponse Scenario runs.
   * @throws ApiError
   */
  public static listApiSandboxRuns({
    slug,
    deployment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the release selected as the sandbox source.
     */
    deployment: string,
  }): CancelablePromise<APISandboxRunsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs',
      path: {
        'slug': slug,
        'deployment': deployment,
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
   * Read progress or the report for a scenario run.
   * @returns APISandboxRunReport Scenario run.
   * @throws ApiError
   */
  public static getApiSandboxRun({
    slug,
    deployment,
    run,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the release selected as the sandbox source.
     */
    deployment: string,
    /**
     * UUID of the scenario run this request addresses.
     */
    run: string,
  }): CancelablePromise<APISandboxRunReport> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs/{run}',
      path: {
        'slug': slug,
        'deployment': deployment,
        'run': run,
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
   * Start a scenario run in a fresh copy of the selected release.
   * Repeat with the same run UUID, scenario revision, and mode to recover the existing run. A partner run waits for the partner's ordered HTTP requests, then runs the final GET with its JSON assertions.
   *
   * @returns APISandboxRunReport Existing scenario run.
   * @throws ApiError
   */
  public static createApiSandboxRun({
    slug,
    deployment,
    run,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the release selected as the sandbox source.
     */
    deployment: string,
    /**
     * UUID of the scenario run this request addresses.
     */
    run: string,
    requestBody: APISandboxRunRequest,
  }): CancelablePromise<APISandboxRunReport> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs/{run}',
      path: {
        'slug': slug,
        'deployment': deployment,
        'run': run,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Issue a one-time invitation for a partner scenario run.
   * An unused link can be replaced. The recipient can redeem it once the pinned sandbox is ready.
   * @returns APISandboxPartnerInviteResponse Partner invitation token.
   * @throws ApiError
   */
  public static issueApiSandboxRunInvite({
    slug,
    deployment,
    run,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the release selected as the sandbox source.
     */
    deployment: string,
    /**
     * UUID of the scenario run this request addresses.
     */
    run: string,
  }): CancelablePromise<APISandboxPartnerInviteResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs/{run}/invite',
      path: {
        'slug': slug,
        'deployment': deployment,
        'run': run,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        410: `Sandbox has ended.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Issue a read-only token for a finished scenario run report.
   * A new link replaces the previous link for this run. The token expires after 24 hours.
   * @returns APISandboxRunShareResponse Shareable report token.
   * @throws ApiError
   */
  public static shareApiSandboxRun({
    slug,
    deployment,
    run,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the release selected as the sandbox source.
     */
    deployment: string,
    /**
     * UUID of the scenario run this request addresses.
     */
    run: string,
  }): CancelablePromise<APISandboxRunShareResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs/{run}/report-link',
      path: {
        'slug': slug,
        'deployment': deployment,
        'run': run,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Invite a partner to verify a webhook receiver.
   * Reserves a one-time invite for a new run ID and an outbound scenario revision. No sandbox is provisioned until the owner starts the run.
   * @returns Problem The sandbox operation returned an HTTP problem.
   * @returns APISandboxReceiverInvite Setup status and one-time token.
   * @throws ApiError
   */
  public static createApiSandboxReceiverInvite({
    slug,
    deployment,
    run,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the release selected as the sandbox source.
     */
    deployment: string,
    /**
     * UUID of the scenario run this request addresses.
     */
    run: string,
    requestBody: APISandboxReceiverInviteRequest,
  }): CancelablePromise<Problem | APISandboxReceiverInvite> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs/{run}/receiver-invite',
      path: {
        'slug': slug,
        'deployment': deployment,
        'run': run,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read the receiver setup status.
   * Read readiness for this release without returning any credentials.
   * @returns APISandboxReceiverInvite Receiver setup status.
   * @returns Problem The sandbox operation returned an HTTP problem.
   * @throws ApiError
   */
  public static getApiSandboxReceiverInvite({
    slug,
    deployment,
    run,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the release selected as the sandbox source.
     */
    deployment: string,
    /**
     * UUID of the scenario run this request addresses.
     */
    run: string,
  }): CancelablePromise<APISandboxReceiverInvite | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs/{run}/receiver-invite',
      path: {
        'slug': slug,
        'deployment': deployment,
        'run': run,
      },
    });
  }
  /**
   * Read the endpoint ownership proof.
   * Use the one-time receiver invite as the bearer token. Configure the exact HTTPS callback URL to return the proof as the GET response body.
   * @returns APISandboxReceiverProof Ownership proof.
   * @returns Problem The sandbox operation returned an HTTP problem.
   * @throws ApiError
   */
  public static getApiSandboxReceiverProof({
    run,
  }: {
    /**
     * UUID of the scenario run this request addresses.
     */
    run: string,
  }): CancelablePromise<APISandboxReceiverProof | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/api-sandbox-runs/{run}/receiver-invite',
      path: {
        'run': run,
      },
    });
  }
  /**
   * Verify the partner receiver and redeem the invitation.
   * Use the one-time invite as the bearer token. The platform makes a redirect-free HTTPS GET to the submitted URL. Successful verification consumes the invite and returns the run-scoped signing secret and outcome token once.
   * @returns APISandboxReceiverCredentials Run-scoped receiver credentials.
   * @returns Problem The sandbox operation returned an HTTP problem.
   * @throws ApiError
   */
  public static verifyApiSandboxReceiver({
    run,
    requestBody,
  }: {
    /**
     * UUID of the scenario run this request addresses.
     */
    run: string,
    requestBody: APISandboxReceiverURL,
  }): CancelablePromise<APISandboxReceiverCredentials | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/api-sandbox-runs/{run}/receiver-invite',
      path: {
        'run': run,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Confirm the partner is ready to receive the callback.
   * Use the outcome token as the bearer token after installing the run signing secret in the test receiver.
   * @returns Problem The sandbox operation returned an HTTP problem.
   * @throws ApiError
   */
  public static readyApiSandboxReceiver({
    run,
  }: {
    /**
     * UUID of the scenario run this request addresses.
     */
    run: string,
  }): CancelablePromise<Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/api-sandbox-runs/{run}/receiver-ready',
      path: {
        'run': run,
      },
    });
  }
  /**
   * Submit the processor outcome for the retried delivery.
   * Use the outcome token as the bearer token. Submit the count of committed business effects for the stable delivery ID after the second attempt. A 409 can indicate the retry has yet to be recorded or the outcome window has closed. A repeat of the same accepted outcome is idempotent while the token is active.
   * @returns Problem The sandbox operation returned an HTTP problem.
   * @throws ApiError
   */
  public static recordApiSandboxReceiverOutcome({
    run,
    requestBody,
  }: {
    /**
     * UUID of the scenario run this request addresses.
     */
    run: string,
    requestBody: APISandboxReceiverOutcome,
  }): CancelablePromise<Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/api-sandbox-runs/{run}/receiver-outcome',
      path: {
        'run': run,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Read a finished run using its report token.
   * @returns APISandboxRunReport Redacted scenario run report.
   * @throws ApiError
   */
  public static readSharedApiSandboxRun({
    run,
  }: {
    /**
     * UUID of the scenario run this request addresses.
     */
    run: string,
  }): CancelablePromise<APISandboxRunReport> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/api-sandbox-runs/{run}/report',
      path: {
        'run': run,
      },
      errors: {
        401: `code: unauthorized`,
        429: `Too many invalid requests.`,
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
   * Read the saved API sandbox scenario for a release.
   * @returns APISandboxScenarioResponse Saved scenario or null when the release has none.
   * @throws ApiError
   */
  public static getReleaseApiSandboxScenario({
    slug,
    deployment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the release selected as the sandbox source.
     */
    deployment: string,
  }): CancelablePromise<APISandboxScenarioResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployments/{deployment}/api-sandbox-scenario',
      path: {
        'slug': slug,
        'deployment': deployment,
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
   * Save the API sandbox scenario for a release.
   * Changes the scenario used for future copies. Existing sandboxes keep their original scenario.
   * @returns APISandboxScenarioResponse Saved scenario and its revision.
   * @throws ApiError
   */
  public static putReleaseApiSandboxScenario({
    slug,
    deployment,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the release selected as the sandbox source.
     */
    deployment: string,
    requestBody: APISandboxScenarioSaveRequest,
  }): CancelablePromise<APISandboxScenarioResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/deployments/{deployment}/api-sandbox-scenario',
      path: {
        'slug': slug,
        'deployment': deployment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * List shareable API sandboxes for a release.
   * Returns owner-visible receipts without invitation credentials.
   * @returns APISandboxListResponse API sandbox receipts.
   * @throws ApiError
   */
  public static listReleaseApiSandboxes({
    slug,
    deployment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the release selected as the sandbox source.
     */
    deployment: string,
  }): CancelablePromise<APISandboxListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployments/{deployment}/api-sandboxes',
      path: {
        'slug': slug,
        'deployment': deployment,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Queue or retrieve an API sandbox.
   * Starts background provisioning of the selected artifact and an isolated PostgreSQL database. Reuse the sandbox UUID to get the existing sandbox after an interrupted response.
   * @returns APISandboxResponse Existing sandbox provisioning receipt.
   * @throws ApiError
   */
  public static ensureReleaseApiSandbox({
    slug,
    deployment,
    sandbox,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the release selected as the sandbox source.
     */
    deployment: string,
    /**
     * UUID of the isolated copy of the release.
     */
    sandbox: string,
    requestBody?: APISandboxCreateRequest,
  }): CancelablePromise<APISandboxResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/deployments/{deployment}/api-sandboxes/{sandbox}',
      path: {
        'slug': slug,
        'deployment': deployment,
        'sandbox': sandbox,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        410: `Sandbox lease has ended.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * End an API sandbox.
   * Revokes sandbox access and removes its workload and fixtures.
   * @returns void
   * @throws ApiError
   */
  public static endReleaseApiSandbox({
    slug,
    deployment,
    sandbox,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the release selected as the sandbox source.
     */
    deployment: string,
    /**
     * UUID of the isolated copy of the release.
     */
    sandbox: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/deployments/{deployment}/api-sandboxes/{sandbox}',
      path: {
        'slug': slug,
        'deployment': deployment,
        'sandbox': sandbox,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Issue an API sandbox invitation.
   * Returns a sandbox-only consumer credential after public verification of the pinned release. The key expires with the sandbox.
   * @returns APISandboxInviteResponse Sandbox invitation.
   * @throws ApiError
   */
  public static createReleaseApiSandboxInvite({
    slug,
    deployment,
    sandbox,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the release selected as the sandbox source.
     */
    deployment: string,
    /**
     * UUID of the isolated copy of the release.
     */
    sandbox: string,
  }): CancelablePromise<APISandboxInviteResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployments/{deployment}/api-sandboxes/{sandbox}/invites',
      path: {
        'slug': slug,
        'deployment': deployment,
        'sandbox': sandbox,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Issue a one-time invite for a private partner copy.
   * The owner can issue a link during provisioning. A new link invalidates any unredeemed link for the copy.
   * @returns APISandboxPartnerInviteResponse One-time invite credential.
   * @throws ApiError
   */
  public static issueReleaseApiSandboxPartnerInvite({
    slug,
    deployment,
    sandbox,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the release selected as the sandbox source.
     */
    deployment: string,
    /**
     * UUID of the isolated copy of the release.
     */
    sandbox: string,
  }): CancelablePromise<APISandboxPartnerInviteResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployments/{deployment}/api-sandboxes/{sandbox}/partner/invite',
      path: {
        'slug': slug,
        'deployment': deployment,
        'sandbox': sandbox,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        410: `The sandbox lease has ended.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Revoke this partner copy's invite and redeemed key.
   * @returns void
   * @throws ApiError
   */
  public static revokeReleaseApiSandboxPartner({
    slug,
    deployment,
    sandbox,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the release selected as the sandbox source.
     */
    deployment: string,
    /**
     * UUID of the isolated copy of the release.
     */
    sandbox: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/deployments/{deployment}/api-sandboxes/{sandbox}/partner',
      path: {
        'slug': slug,
        'deployment': deployment,
        'sandbox': sandbox,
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
   * Exchange a one-time partner invite for a sandbox key.
   * Supply the invite token in the Authorization bearer header. The key and recipient guide are returned once after sandbox verification.
   * @returns APISandboxInviteResponse Redeemed sandbox key and scenario guide.
   * @throws ApiError
   */
  public static redeemApiSandboxPartnerInvite({
    sandbox,
  }: {
    /**
     * UUID of the isolated copy of the release.
     */
    sandbox: string,
  }): CancelablePromise<APISandboxInviteResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/api-sandboxes/{sandbox}/redeem',
      path: {
        'sandbox': sandbox,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        409: `code: conflict`,
        429: `Too many invalid redemption attempts.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Read an API sandbox invitation.
   * Authenticates with the invitation credential and returns the exact sandbox URL and matching OpenAPI URL.
   * @returns APISandboxResponse Sandbox access and release receipt.
   * @throws ApiError
   */
  public static getApiSandboxInvite({
    sandbox,
  }: {
    /**
     * UUID of the isolated copy of the release.
     */
    sandbox: string,
  }): CancelablePromise<APISandboxResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/api-sandboxes/{sandbox}/invite',
      path: {
        'sandbox': sandbox,
      },
      errors: {
        401: `code: unauthorized`,
      },
    });
  }
}
