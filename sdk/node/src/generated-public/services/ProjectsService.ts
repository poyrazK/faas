/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AddProjectAppRequest } from '../models/AddProjectAppRequest.js';
import type { ApplyCachedProjectPlanRequest } from '../models/ApplyCachedProjectPlanRequest.js';
import type { ApplyResponse } from '../models/ApplyResponse.js';
import type { AppResponse } from '../models/AppResponse.js';
import type { BrowserPromotionApprovalExchange } from '../models/BrowserPromotionApprovalExchange.js';
import type { BrowserPromotionApprovalRequest } from '../models/BrowserPromotionApprovalRequest.js';
import type { BrowserPromotionApprovalResponse } from '../models/BrowserPromotionApprovalResponse.js';
import type { CreateProjectEnvironmentApprovalRequest } from '../models/CreateProjectEnvironmentApprovalRequest.js';
import type { CreateProjectEnvironmentBranchRequest } from '../models/CreateProjectEnvironmentBranchRequest.js';
import type { CreateProjectEnvironmentRequest } from '../models/CreateProjectEnvironmentRequest.js';
import type { CreateProjectRequest } from '../models/CreateProjectRequest.js';
import type { DecideEnvironmentChangeRequest } from '../models/DecideEnvironmentChangeRequest.js';
import type { DecideEnvironmentChangeResponse } from '../models/DecideEnvironmentChangeResponse.js';
import type { EnvironmentChange } from '../models/EnvironmentChange.js';
import type { EnvironmentPromotionReceipt } from '../models/EnvironmentPromotionReceipt.js';
import type { EnvironmentRollbackReceipt } from '../models/EnvironmentRollbackReceipt.js';
import type { ExtendProjectEnvironmentBranchRequest } from '../models/ExtendProjectEnvironmentBranchRequest.js';
import type { ListEnvironmentChangesResponse } from '../models/ListEnvironmentChangesResponse.js';
import type { PlanResponse } from '../models/PlanResponse.js';
import type { ProjectApplyRequest } from '../models/ProjectApplyRequest.js';
import type { ProjectDeletePreviewResponse } from '../models/ProjectDeletePreviewResponse.js';
import type { ProjectDeploymentCheckRequest } from '../models/ProjectDeploymentCheckRequest.js';
import type { ProjectDeploymentReadiness } from '../models/ProjectDeploymentReadiness.js';
import type { ProjectEnvironmentApprovalResponse } from '../models/ProjectEnvironmentApprovalResponse.js';
import type { ProjectEnvironmentApprovalStatusResponse } from '../models/ProjectEnvironmentApprovalStatusResponse.js';
import type { ProjectEnvironmentBranchListResponse } from '../models/ProjectEnvironmentBranchListResponse.js';
import type { ProjectEnvironmentConfigDiffResponse } from '../models/ProjectEnvironmentConfigDiffResponse.js';
import type { ProjectEnvironmentConfigResponse } from '../models/ProjectEnvironmentConfigResponse.js';
import type { ProjectEnvironmentConfigVersionsResponse } from '../models/ProjectEnvironmentConfigVersionsResponse.js';
import type { ProjectEnvironmentDiffResponse } from '../models/ProjectEnvironmentDiffResponse.js';
import type { ProjectEnvironmentEdgePolicyResponse } from '../models/ProjectEnvironmentEdgePolicyResponse.js';
import type { ProjectEnvironmentPromotionListResponse } from '../models/ProjectEnvironmentPromotionListResponse.js';
import type { ProjectEnvironmentPromotionPreviewResponse } from '../models/ProjectEnvironmentPromotionPreviewResponse.js';
import type { ProjectEnvironmentPromotionResponse } from '../models/ProjectEnvironmentPromotionResponse.js';
import type { ProjectEnvironmentPromotionSecretPreviewRequest } from '../models/ProjectEnvironmentPromotionSecretPreviewRequest.js';
import type { ProjectEnvironmentPromotionStatusResponse } from '../models/ProjectEnvironmentPromotionStatusResponse.js';
import type { ProjectEnvironmentQueueBindingsResponse } from '../models/ProjectEnvironmentQueueBindingsResponse.js';
import type { ProjectEnvironmentReleaseListResponse } from '../models/ProjectEnvironmentReleaseListResponse.js';
import type { ProjectEnvironmentResponse } from '../models/ProjectEnvironmentResponse.js';
import type { ProjectEnvironmentRoutePolicyResponse } from '../models/ProjectEnvironmentRoutePolicyResponse.js';
import type { ProjectEnvironmentSharedSecretResponse } from '../models/ProjectEnvironmentSharedSecretResponse.js';
import type { ProjectEnvironmentSharedSecretsResponse } from '../models/ProjectEnvironmentSharedSecretsResponse.js';
import type { ProjectEnvironmentStateResponse } from '../models/ProjectEnvironmentStateResponse.js';
import type { ProjectImageUploadRequest } from '../models/ProjectImageUploadRequest.js';
import type { ProjectMigrationRecoveryRequest } from '../models/ProjectMigrationRecoveryRequest.js';
import type { ProjectPromotionControl } from '../models/ProjectPromotionControl.js';
import type { ProjectPromotionControlRequest } from '../models/ProjectPromotionControlRequest.js';
import type { ProjectReleaseControlRequest } from '../models/ProjectReleaseControlRequest.js';
import type { ProjectReleaseSecretStageRequest } from '../models/ProjectReleaseSecretStageRequest.js';
import type { ProjectReleaseSecretStageResponse } from '../models/ProjectReleaseSecretStageResponse.js';
import type { ProjectResponse } from '../models/ProjectResponse.js';
import type { ProjectRollbackHistory } from '../models/ProjectRollbackHistory.js';
import type { ProjectRollbackOperation } from '../models/ProjectRollbackOperation.js';
import type { ProjectRollbackProtection } from '../models/ProjectRollbackProtection.js';
import type { ProjectRollbackRequest } from '../models/ProjectRollbackRequest.js';
import type { ProjectRollbackResumeRequest } from '../models/ProjectRollbackResumeRequest.js';
import type { ProjectRollbackTargets } from '../models/ProjectRollbackTargets.js';
import type { ProjectRollbackUndoRequest } from '../models/ProjectRollbackUndoRequest.js';
import type { ProjectScanRequest } from '../models/ProjectScanRequest.js';
import type { ProjectSourceRefScanRequest } from '../models/ProjectSourceRefScanRequest.js';
import type { ProjectSubmissionReceipt } from '../models/ProjectSubmissionReceipt.js';
import type { ProjectSummaryResponse } from '../models/ProjectSummaryResponse.js';
import type { PromoteProjectEnvironmentRequest } from '../models/PromoteProjectEnvironmentRequest.js';
import type { ProtectProjectRollbackDeployRequest } from '../models/ProtectProjectRollbackDeployRequest.js';
import type { ReplaceProjectEnvironmentQueueBindingsRequest } from '../models/ReplaceProjectEnvironmentQueueBindingsRequest.js';
import type { ResumeEnvironmentAutomationResponse } from '../models/ResumeEnvironmentAutomationResponse.js';
import type { SecretHistoryPurgeResponse } from '../models/SecretHistoryPurgeResponse.js';
import type { SetProjectEnvironmentSharedSecretRequest } from '../models/SetProjectEnvironmentSharedSecretRequest.js';
import type { UpdateProjectEnvironmentConfigRequest } from '../models/UpdateProjectEnvironmentConfigRequest.js';
import type { UpdateProjectEnvironmentEdgePolicyRequest } from '../models/UpdateProjectEnvironmentEdgePolicyRequest.js';
import type { UpdateProjectEnvironmentRequest } from '../models/UpdateProjectEnvironmentRequest.js';
import type { UpdateProjectEnvironmentRoutePolicyRequest } from '../models/UpdateProjectEnvironmentRoutePolicyRequest.js';
import type { UpdateProjectRequest } from '../models/UpdateProjectRequest.js';
import type { UploadSessionResponse } from '../models/UploadSessionResponse.js';
import type { UploadStartResponse } from '../models/UploadStartResponse.js';
import type { CancelablePromise } from '../../generated/core/CancelablePromise.js';
import { OpenAPI } from '../../generated/core/OpenAPI.js';
import { request as __request } from '../../generated/core/request.js';
export class ProjectsService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * Create an empty project without a deploy.
   * Creates the project and its protected production environment. The first
   * deploy into the same slug reuses the project. Answers 409 when the slug
   * is taken (project_exists) or the account holds the most projects it may
   * (project_limit).
   *
   * @returns ProjectResponse The created project, without workloads.
   * @throws ApiError
   */
  public static createProject({
    requestBody,
  }: {
    requestBody: CreateProjectRequest,
  }): CancelablePromise<ProjectResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/create',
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Deploy an account-owned reviewed project source without another upload.
   * Applies the exact archive retained by a project scan, not the current
   * head of a mutable Git ref. The normal scanner and apply admission gates
   * run again. The account-scoped source expires after one hour; rescan on
   * preview_expired. Initial secrets require secrets:write or admin and are
   * sealed before any deployment is enqueued. Failed configuration starts
   * no builds; saved apps and any completed configuration remain available
   * for correction. Values are never included in responses or scan plans.
   *
   * @returns ApplyResponse Project applied with per-workload deployment receipts.
   * @throws ApiError
   */
  public static applyCachedProjectPlan({
    requestBody,
    deploymentAttemptId,
  }: {
    requestBody: ApplyCachedProjectPlanRequest,
    /**
     * Durable project submission identity. Persist before apply; after an uncertain response inspect the receipt instead of resubmitting.
     */
    deploymentAttemptId?: string,
  }): CancelablePromise<ApplyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/apply-plan',
      headers: {
        'Deployment-Attempt-ID': deploymentAttemptId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        403: `The caller lacks deployment or secret write permission.`,
        409: `The plan is stale, blocked, or requires environment approval.`,
        410: `The account-owned reviewed source expired; scan again.`,
      },
    });
  }
  /**
   * Stage a local image for one service of a project apply.
   * Opens a resumable image-archive upload session for a Compose service of a project that `gregale deploy --local-images` supplies from local Docker. Chunks use the /v1/uploads protocol, addressed with `upload_id`. The session cannot be committed on its own: the project apply names it in `local_images` and deploys it. Requires the local_image_deploys capability.
   * @returns UploadStartResponse Staged image upload opened.
   * @throws ApiError
   */
  public static startProjectImageUpload({
    requestBody,
  }: {
    requestBody: ProjectImageUploadRequest,
  }): CancelablePromise<UploadStartResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/_image-uploads',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Read the offset and state of a staged image upload for a project.
   * @returns UploadSessionResponse The staged image upload's state and offset.
   * @throws ApiError
   */
  public static getProjectImageUpload({
    uploadId,
  }: {
    /**
     * The staged image upload's id, from the response that opened it.
     */
    uploadId: string,
  }): CancelablePromise<UploadSessionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/_image-uploads',
      query: {
        'upload_id': uploadId,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Append a chunk to a staged image upload for a project.
   * @returns string Chunk appended to the staged image upload.
   * @throws ApiError
   */
  public static appendProjectImageUpload({
    uploadId,
    uploadOffset,
    requestBody,
  }: {
    /**
     * The staged image upload's id, from the response that opened it.
     */
    uploadId: string,
    /**
     * Byte offset of this chunk in the staged image archive; it must equal the server's current offset.
     */
    uploadOffset: number,
    requestBody: Blob,
  }): CancelablePromise<string> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/projects/_image-uploads',
      headers: {
        'Upload-Offset': uploadOffset,
      },
      query: {
        'upload_id': uploadId,
      },
      body: requestBody,
      mediaType: 'application/offset+octet-stream',
      responseHeader: 'Upload-Offset',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        404: `code: not_found`,
        409: `code: conflict`,
        410: `code: upload_session_expired — the resumable-upload session has been swept by the reaper and cannot be appended to or committed. The CLI is expected to detect this on the first PATCH/COMMIT after expiry and mint a fresh session.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
      },
    });
  }
  /**
   * Cancel a staged image upload for a project.
   * @returns void
   * @throws ApiError
   */
  public static cancelProjectImageUpload({
    uploadId,
  }: {
    /**
     * The staged image upload's id, from the response that opened it.
     */
    uploadId: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/projects/_image-uploads',
      query: {
        'upload_id': uploadId,
      },
      errors: {
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Scan an uploaded tarball and return a deploy plan.
   * Dry-run. Accepts a multipart upload (`source=<tar.gz>`,
   * `project_slug`, `production_branch`, `install_id`, `only`)
   * and returns a PlanResponse with the discovered workloads,
   * managed services, derived scan_source, and a plan_token
   * that the apply endpoint can echo back to skip the
   * second extract.
   *
   * On over-quota the response carries `can_apply=false`
   * (and `crons_not_allowed=true` for Free plan) so the CLI
   * can branch without a second request.
   *
   * @returns PlanResponse The deploy plan.
   * @throws ApiError
   */
  public static scanProject({
    formData,
    projectAddServices,
    projectStabilization,
    projectProgressive,
    projectWorkerHealth,
    projectReleaseMode,
  }: {
    formData: ProjectScanRequest,
    /**
     * Require planned HTTP source service additions; disabled until native qualification. No removals or configuration changes.
     */
    projectAddServices?: 'required',
    /**
     * Plan a progressive release with ten minutes of monitoring after rollout success.
     */
    projectStabilization?: 'required',
    /**
     * Preview a progressive project rollout with immutable paired configuration and verified health.
     */
    projectProgressive?: 'required',
    /**
     * Require real worker job outcomes in an atomic verified worker release.
     */
    projectWorkerHealth?: 'required',
    /**
     * Set atomic to preview a source-only safe project release against the active production graph.
     */
    projectReleaseMode?: 'atomic' | 'atomic-verify' | 'atomic-config-verify' | 'atomic-migrate-verify' | 'atomic-config-migrate-verify' | 'atomic-verify-workers' | 'atomic-config-verify-workers' | 'atomic-migrate-verify-workers' | 'atomic-config-migrate-verify-workers',
  }): CancelablePromise<PlanResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/scan',
      headers: {
        'Project-Add-Services': projectAddServices,
        'Project-Stabilization': projectStabilization,
        'Project-Progressive': projectProgressive,
        'Project-Worker-Health': projectWorkerHealth,
        'Project-Release-Mode': projectReleaseMode,
      },
      formData: formData,
      mediaType: 'multipart/form-data',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: cron_invalid | plan_crons_not_allowed | plan_cron_quota`,
        403: `code: plan_limit_apps | plan_limit_ram | plan_limit_concurrency | plan_min_instances_not_allowed | plan_limit_secrets | plan_cron_quota | app_layer_too_large | image_egress_denied`,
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
   * Scan a connected GitHub repository and return a deploy plan.
   * Resolves a durable GitHub App installation owned by the authenticated
   * account, fetches the selected ref through the GitHub integration, and runs the same
   * read-only scanner as the multipart upload endpoint. The installation
   * token remains inside the control plane. When `install_id` is omitted,
   * exactly one connected installation must be able to access `repo`.
   *
   * @returns PlanResponse The deploy plan generated from the fetched repository.
   * @throws ApiError
   */
  public static scanProjectSourceRef({
    requestBody,
  }: {
    requestBody: ProjectSourceRefScanRequest,
  }): CancelablePromise<PlanResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/scan/source-ref',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        413: `code: source_too_large`,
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
   * Read a durable project apply acceptance receipt.
   * Recover the selected workload set and accepted deployment identities for an owned attempt. Reads do not enqueue builds, change configuration, or restart interrupted submissions.
   * @returns ProjectSubmissionReceipt Current project submission and accepted workload identities. Reads never enqueue builds.
   * @throws ApiError
   */
  public static getProjectSubmission({
    attemptId,
  }: {
    /**
     * The opaque project apply attempt recorded before submission.
     */
    attemptId: string,
  }): CancelablePromise<ProjectSubmissionReceipt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/project-submissions/{attempt_id}',
      path: {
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Control an owned progressive deployment or admit planned schema cleanup.
   * Persist a generation-fenced operator decision. Before full activation abort preserves the unchanged baseline. At full traffic new unassigned work is blocked while fresh baseline health permits paired graph/config restoration. Recovery retries that bounded verification without forcing health or overwriting newer intent. Reusing the same request identity and generation is idempotent. Contract admission additionally requires fresh current health and drained retained versions and work; it permanently fences retired deployments before queuing the source-declared cleanup task.
   * @returns ProjectSubmissionReceipt Durable decision and current receipt; acceptance does not imply restoration has completed.
   * @throws ApiError
   */
  public static controlProjectRelease({
    attemptId,
    action,
    requestBody,
  }: {
    /**
     * Durable project deployment attempt.
     */
    attemptId: string,
    /**
     * Abort a running canary, retry baseline recovery, or run declared schema cleanup after stabilization and drain barriers.
     */
    action: 'abort' | 'recover' | 'contract' | 'resolve-contract',
    requestBody: (ProjectReleaseControlRequest | ProjectMigrationRecoveryRequest),
  }): CancelablePromise<ProjectSubmissionReceipt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/project-submissions/{attempt_id}/{action}',
      path: {
        'attempt_id': attemptId,
        'action': action,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        410: `Retained rollback baseline expired; deploy a compatible replacement.`,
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
   * Build an existing HTTP project and atomically publish its ready release.
   * Requires an active production release set, the complete project, no_triggers=true, and a durable attempt. Candidates receive zero traffic and publish only after every candidate completes readiness. Project-Add-Services opts into independent HTTP source additions behind native qualification admission. All serving services must remain unchanged. Additions cannot combine with configuration, secrets, migrations, workers or progressive rollout. Verified releases probe existing critical routes and restore the original membership on regression; new services are checked by startup readiness. Failed or withdrawn additions remain quota-counted reservations without a default route and may be retried with identical settings.
   * @returns ApplyResponse Accepted candidate deployments and durable safe release state.
   * @throws ApiError
   */
  public static safeApplyProject({
    deploymentAttemptId,
    formData,
    projectAddServices,
    projectStabilization,
    projectProgressive,
    projectWorkerHealth,
    projectReleaseMode,
    planToken,
  }: {
    /**
     * Durable identity for this safe project submission and release operation.
     */
    deploymentAttemptId: string,
    formData: ProjectApplyRequest,
    /**
     * Apply the scanned independent HTTP service additions after native qualification; preserve existing membership and configuration.
     */
    projectAddServices?: 'required',
    /**
     * Require ten minutes of guarded health monitoring after progressive rollout success.
     */
    projectStabilization?: 'required',
    /**
     * Submit a progressive project rollout behind native qualification admission.
     */
    projectProgressive?: 'required',
    /**
     * Keep the required worker delivery health policy when applying the scanned release.
     */
    projectWorkerHealth?: 'required',
    /**
     * atomic-verify enables durable probes; atomic-config-verify pairs configuration; atomic-migrate-verify and atomic-config-migrate-verify also admit one backward-compatible migration.
     */
    projectReleaseMode?: 'atomic' | 'atomic-verify' | 'atomic-config-verify' | 'atomic-migrate-verify' | 'atomic-config-migrate-verify' | 'atomic-verify-workers' | 'atomic-config-verify-workers' | 'atomic-migrate-verify-workers' | 'atomic-config-migrate-verify-workers',
    /**
     * Scan token bound to the safe release baseline.
     */
    planToken?: string,
  }): CancelablePromise<ApplyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/safe-deploy',
      headers: {
        'Project-Add-Services': projectAddServices,
        'Project-Stabilization': projectStabilization,
        'Project-Progressive': projectProgressive,
        'Project-Worker-Health': projectWorkerHealth,
        'Project-Release-Mode': projectReleaseMode,
        'Deployment-Attempt-ID': deploymentAttemptId,
      },
      query: {
        'plan_token': planToken,
      },
      formData: formData,
      mediaType: 'multipart/form-data',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List durable projects owned by the current account.
   * @returns ProjectSummaryResponse Account-scoped project summaries.
   * @throws ApiError
   */
  public static listProjects(): CancelablePromise<Array<ProjectSummaryResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects',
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
   * Apply a deploy plan in one transaction.
   * Accepts the same multipart body as /scan plus an optional
   * `plan_token` query parameter echoing the dry-run token. On
   * success the response carries the inserted project_id and
   * per-app IDs so the CLI's `--yes` flow can render
   * `applied: <slug> → <app_id>`. On quota the response is
   * the matching RFC 7807 problem (402 Free crons, 403 apps
   * or cron cap) with zero rows inserted.
   *
   * The apply handler resolves workload-name → app_id from
   * the just-inserted apps and inserts crons in a follow-up
   * pass; the quota check ran inside ApplyProjectPlan's Tx.
   *
   * @returns ApplyResponse The applied project + apps + crons.
   * @throws ApiError
   */
  public static applyProject({
    formData,
    projectRetryTargets,
    deploymentAttemptId,
    planToken,
    idempotencyKey,
  }: {
    formData: ProjectApplyRequest,
    /**
     * JSON object mapping selected app IDs to their latest failed deployment IDs. Requires Deployment-Attempt-ID, exact only selection, no_triggers=true, and no secret or exclusion changes. Forces unchanged workloads to rebuild; rejects stale targets. Acceptance checks the target under the app lock.
     */
    projectRetryTargets?: string,
    /**
     * Durable project submission identity. Reuse only for the same request; inspect its receipt after an uncertain response.
     */
    deploymentAttemptId?: string,
    /**
     * Echo of the dry-run plan_token (base64-JSON). Omit to skip the cache.
     */
    planToken?: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ApplyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects',
      headers: {
        'Project-Retry-Targets': projectRetryTargets,
        'Deployment-Attempt-ID': deploymentAttemptId,
        'Idempotency-Key': idempotencyKey,
      },
      query: {
        'plan_token': planToken,
      },
      formData: formData,
      mediaType: 'multipart/form-data',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: cron_invalid | plan_crons_not_allowed | plan_cron_quota`,
        403: `code: plan_limit_apps | plan_limit_ram | plan_limit_concurrency | plan_min_instances_not_allowed | plan_limit_secrets | plan_cron_quota | app_layer_too_large | image_egress_denied`,
        409: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Stage encrypted application secret versions for an atomic HTTP release.
   * Requires MFA and secrets write permission. Admission defaults off pending native qualification. Values are encrypted before persistence; the response contains opaque version IDs. Request replay is bounded to the staging window. Existing production keys only; managed credentials are unsupported.
   * @returns ProjectReleaseSecretStageResponse Immutable staged version references, without encrypted or plaintext values.
   * @throws ApiError
   */
  public static stageProjectReleaseSecrets({
    slug,
    requestBody,
  }: {
    /**
     * Existing project slug owning the proposed secret snapshots.
     */
    slug: string,
    requestBody: ProjectReleaseSecretStageRequest,
  }): CancelablePromise<ProjectReleaseSecretStageResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/release-secrets',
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
   * Check project deployment or environment promotion readiness without submitting work.
   * Evaluates declared metadata and current account/project state without source
   * uploads, credential staging, probe execution, builds, approvals or writes.
   * Only key names and bounded remedies appear in the report. Status is blocked
   * when a definite blocker exists, otherwise unknown when a required read fails,
   * otherwise ready. Ready applies to control-plane prerequisites; deployment
   * still validates source bytes and runtime health. A state hash is provided
   * only when required state was readable. It is a comparison identity, not
   * an approval or an apply token. Deployment admission remains authoritative.
   *
   * @returns ProjectDeploymentReadiness Current prerequisite report, including blocked and unknown outcomes.
   * @throws ApiError
   */
  public static checkProjectDeployment({
    slug,
    requestBody,
  }: {
    /**
     * Project slug in the authenticated account; a missing project can be checked as a proposed first deployment.
     */
    slug: string,
    requestBody: ProjectDeploymentCheckRequest,
  }): CancelablePromise<ProjectDeploymentReadiness> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/deployment-readiness',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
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
   * Inspect a project, its workloads, exclusions, and latest status.
   * @returns ProjectResponse Project recovery and workload state.
   * @throws ApiError
   */
  public static getProject({
    slug,
    includeRollback,
  }: {
    /**
     * Project slug to inspect, update, or delete in the authenticated account.
     */
    slug: string,
    /**
     * Include recorded membership and predecessor revisions for the latest serving project deploy, when available.
     */
    includeRollback?: boolean,
  }): CancelablePromise<ProjectResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}',
      path: {
        'slug': slug,
      },
      query: {
        'include_rollback': includeRollback,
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
   * Update a project's repository binding or production branch.
   * @returns ProjectResponse Updated project state.
   * @throws ApiError
   */
  public static updateProject({
    slug,
    requestBody,
  }: {
    /**
     * Project slug to inspect, update, or delete in the authenticated account.
     */
    slug: string,
    requestBody: UpdateProjectRequest,
  }): CancelablePromise<ProjectResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/projects/{slug}',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Delete a project and detach its live workloads.
   * The apps remain live. Their project_id is cleared by the database
   * foreign-key action. While the project's services call each other by
   * service name, deletion is refused with 409
   * project_services_call_each_other, because detached services no longer
   * resolve those names; pass detach_services=true once they do not.
   *
   * @returns void
   * @throws ApiError
   */
  public static deleteProject({
    slug,
    detachServices,
  }: {
    /**
     * Project slug to inspect, update, or delete in the authenticated account.
     */
    slug: string,
    /**
     * Confirms the project's services no longer call each other by service name.
     */
    detachServices?: boolean,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/projects/{slug}',
      path: {
        'slug': slug,
      },
      query: {
        'detach_services': detachServices,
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
   * Move a standalone app into a project.
   * The app keeps its slug, URL, domains, secrets and deployments, and its
   * production deployment becomes the project's production lane, so the
   * project's full environment clones copy it. The move is refused with
   * 409 when the app is already in a project
   * (project_app_already_in_project), has deployments outside production
   * (project_app_has_scoped_deployments), its name is taken in the project
   * (project_workload_name_taken), the project is linked to a repository
   * or has published a release (project_app_managed), or the app and the
   * project have different owners (project_app_owner_mismatch). Previews,
   * sandboxes, developer copies and functions are refused with 422
   * (project_app_not_movable). A move cannot be undone yet. With
   * stop_scopes the app's non-production scopes stop serving in the same
   * step instead of refusing the move; their settings stay.
   *
   * @returns AppResponse The moved app.
   * @throws ApiError
   */
  public static addAppToProject({
    slug,
    requestBody,
  }: {
    /**
     * Project slug the app joins.
     */
    slug: string,
    requestBody: AddProjectAppRequest,
  }): CancelablePromise<AppResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/apps',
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
   * Preview a project rollback and its service blockers.
   * @returns ProjectRollbackOperation Read-only rollback plan with no operation ID. A runnable plan includes a hash that can be supplied when starting it.
   * @throws ApiError
   */
  public static previewProjectRollback({
    slug,
    toDeploy,
    all = false,
    acknowledgeReleases = false,
    verify = false,
    verifyBeforeCutover = false,
    stabilizeForSeconds,
    verifyLiveTraffic = false,
    undoOnHealthFailure = false,
    undoOnLiveTrafficFailure = false,
  }: {
    /**
     * Slug of the project whose rollback plan is being previewed.
     */
    slug: string,
    /**
     * Restore the production revisions recorded for this project deploy. Used without all.
     */
    toDeploy?: string,
    /**
     * Select each serving service and its current predecessor.
     */
    all?: boolean,
    /**
     * Acknowledge the release commands the rollback crosses.
     */
    acknowledgeReleases?: boolean,
    /**
     * Include configured HTTP health verification in the plan.
     */
    verify?: boolean,
    /**
     * Include configured HTTP probes of prepared revisions before moving project traffic. Requires verify.
     */
    verifyBeforeCutover?: boolean,
    /**
     * Require this many seconds of healthy post-cutover HTTP probes before advancing. A positive value requires verify.
     */
    stabilizeForSeconds?: number,
    /**
     * Require healthy production 5xx budgets for restored revisions before advancing. Requires verify.
     */
    verifyLiveTraffic?: boolean,
    /**
     * Include automatic undo of switched services on a confirmed health probe 5xx. Requires verify.
     */
    undoOnHealthFailure?: boolean,
    /**
     * Include automatic undo of switched services on a reconfirmed production 5xx budget breach. Requires verify_live_traffic.
     */
    undoOnLiveTrafficFailure?: boolean,
  }): CancelablePromise<ProjectRollbackOperation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/rollbacks/preview',
      path: {
        'slug': slug,
      },
      query: {
        'to_deploy': toDeploy,
        'all': all,
        'acknowledge_releases': acknowledgeReleases,
        'verify': verify,
        'verify_before_cutover': verifyBeforeCutover,
        'stabilize_for_seconds': stabilizeForSeconds,
        'verify_live_traffic': verifyLiveTraffic,
        'undo_on_health_failure': undoOnHealthFailure,
        'undo_on_live_traffic_failure': undoOnLiveTrafficFailure,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The rollback intent conflicts with current project state.`,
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
   * List recorded project deploys to preview for rollback.
   * Return up to 20 recent deploy groups whose recorded members have served and still belong to the project, with any active artifact protection. Preview checks artifact availability and current policy.
   * @returns ProjectRollbackTargets Recent deploys in order of their newest member creation time.
   * @throws ApiError
   */
  public static listProjectRollbackTargets({
    slug,
  }: {
    /**
     * Slug of the project whose recorded deploys are being listed.
     */
    slug: string,
  }): CancelablePromise<ProjectRollbackTargets> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/rollbacks/targets',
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
   * Protect the artifacts of a recorded project deploy.
   * Verify and hold the recorded members' root filesystems, sidecar layers, and signatures together. An active hold for the same artifacts can be extended.
   * @returns ProjectRollbackProtection Artifact protection and its expiry.
   * @throws ApiError
   */
  public static protectProjectRollbackDeploy({
    slug,
    deploy,
    requestBody,
  }: {
    /**
     * Slug of the project that owns the deploy artifacts.
     */
    slug: string,
    /**
     * ID of the recorded deploy group whose artifacts will be protected.
     */
    deploy: string,
    requestBody: ProtectProjectRollbackDeployRequest,
  }): CancelablePromise<ProjectRollbackProtection> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/rollbacks/targets/{deploy}/protection',
      path: {
        'slug': slug,
        'deploy': deploy,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `A recorded member is ineligible, its artifact is unavailable, or the deploy changed during verification.`,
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
   * List recent project rollbacks and undos.
   * Return up to 20 receipts, with the running operation first and the rest newest first.
   * @returns ProjectRollbackHistory Recent operation summaries for this project.
   * @throws ApiError
   */
  public static listProjectRollbacks({
    slug,
  }: {
    /**
     * Slug of the project to roll back or list rollback operations for.
     */
    slug: string,
  }): CancelablePromise<ProjectRollbackHistory> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/rollbacks',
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
   * Start a durable project rollback.
   * Gregale checks all targeted services, then saves the exact plan and advances it in the background. Supply expected_plan_hash to apply a reviewed preview. An accepted request_id returns the current state of its saved receipt on retry with the same options.
   * @returns ProjectRollbackOperation The plan is blocked or empty, or a retried request has a blocked or completed receipt.
   * @throws ApiError
   */
  public static startProjectRollback({
    slug,
    requestBody,
  }: {
    /**
     * Slug of the project to roll back or list rollback operations for.
     */
    slug: string,
    requestBody: ProjectRollbackRequest,
  }): CancelablePromise<ProjectRollbackOperation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/rollbacks',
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
        409: `The intent conflicts with current project state, the reviewed plan changed, or the request ID was accepted with different options. An existing running rollback is identified in the problem.`,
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
   * Read a durable project rollback receipt.
   * @returns ProjectRollbackOperation Current operation status, blockers, and service receipts.
   * @throws ApiError
   */
  public static getProjectRollback({
    slug,
    operation,
  }: {
    /**
     * Slug of the project that owns the rollback receipt.
     */
    slug: string,
    /**
     * ID of the operation whose receipt is requested.
     */
    operation: string,
  }): CancelablePromise<ProjectRollbackOperation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/rollbacks/{operation}',
      path: {
        'slug': slug,
        'operation': operation,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The project cannot provide this rollback receipt in its current state.`,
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
   * Retry a blocked project rollback using its saved plan.
   * Supply the resume preview hash to admit the reviewed plan. Retrying an accepted hash returns the same receipt without starting another attempt.
   * @returns ProjectRollbackOperation Current receipt after requesting that the operation continue.
   * @throws ApiError
   */
  public static resumeProjectRollback({
    slug,
    operation,
    requestBody,
  }: {
    /**
     * Slug of the project whose rollback is resuming.
     */
    slug: string,
    /**
     * ID of the paused rollback or undo to continue.
     */
    operation: string,
    requestBody?: ProjectRollbackResumeRequest,
  }): CancelablePromise<ProjectRollbackOperation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/rollbacks/{operation}/resume',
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
        409: `The operation cannot resume, or the reviewed resume plan has changed.`,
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
   * Preview the remaining steps of a paused project rollback or undo.
   * Returns completed and pending cutovers, planned verification, and any current blockers. A runnable preview includes a resume plan hash and the existing operation ID.
   * @returns ProjectRollbackOperation Read-only resume plan for the paused operation.
   * @throws ApiError
   */
  public static previewProjectRollbackResume({
    slug,
    operation,
  }: {
    /**
     * Slug of the project whose paused rollback is being reviewed for resume.
     */
    slug: string,
    /**
     * ID of the paused operation to check before resuming.
     */
    operation: string,
  }): CancelablePromise<ProjectRollbackOperation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/rollbacks/{operation}/resume/preview',
      path: {
        'slug': slug,
        'operation': operation,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The operation is unavailable for resume preview.`,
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
   * Pause a running project rollback or undo.
   * Close the cutover gate, settle committed handoffs, and release unused preparations. Repeating a pause returns the same receipt.
   * @returns ProjectRollbackOperation The operation is already paused or blocked.
   * @throws ApiError
   */
  public static pauseProjectRollback({
    slug,
    operation,
  }: {
    /**
     * Slug of the project whose rollback is being paused.
     */
    slug: string,
    /**
     * ID of the running rollback or undo to pause.
     */
    operation: string,
  }): CancelablePromise<ProjectRollbackOperation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/rollbacks/{operation}/pause',
      path: {
        'slug': slug,
        'operation': operation,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The project rollback has already completed.`,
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
   * Undo completed cutovers of a paused project rollback.
   * Preflight and restore the exact original revisions in reverse cutover order. Supply the preview hash to admit only the reviewed plan. Repeated requests with the same options return the same undo receipt.
   * @returns ProjectRollbackOperation Previously accepted undo is blocked or complete.
   * @throws ApiError
   */
  public static undoProjectRollback({
    slug,
    operation,
    requestBody,
  }: {
    /**
     * Slug of the project whose switched revisions are being restored.
     */
    slug: string,
    /**
     * The paused project rollback to undo.
     */
    operation: string,
    requestBody?: ProjectRollbackUndoRequest,
  }): CancelablePromise<ProjectRollbackOperation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/rollbacks/{operation}/undo',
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
        409: `Undo is unavailable, the reviewed plan changed, or a serving revision or release check conflicts with the saved rollback.`,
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
   * Preview the exact undo of a paused project rollback.
   * Returns the inverse cutovers in execution order, crossed release runs, and any blockers. A runnable preview includes a hash for undo admission.
   * @returns ProjectRollbackOperation The read-only undo plan, with no operation ID.
   * @throws ApiError
   */
  public static previewProjectRollbackUndo({
    slug,
    operation,
    acknowledgeReleases = false,
  }: {
    /**
     * Slug of the project whose inverse cutovers are being previewed.
     */
    slug: string,
    /**
     * ID of the paused rollback whose completed cutovers would be undone.
     */
    operation: string,
    /**
     * Acknowledge the release runs crossed by the previewed undo.
     */
    acknowledgeReleases?: boolean,
  }): CancelablePromise<ProjectRollbackOperation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/rollbacks/{operation}/undo/preview',
      path: {
        'slug': slug,
        'operation': operation,
      },
      query: {
        'acknowledge_releases': acknowledgeReleases,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The source cannot be undone or already has a linked undo.`,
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
   * Enable the crons a full environment clone copied paused.
   * Enables only the copied crons the source environment ran. A cron the source had disabled, or one enabled or disabled since, stays as it is.
   * @returns ResumeEnvironmentAutomationResponse Crons enabled in the environment.
   * @throws ApiError
   */
  public static resumeEnvironmentAutomation({
    slug,
    environment,
  }: {
    /**
     * Project whose stage automation is resumed.
     */
    slug: string,
    /**
     * Stage whose paused automation is enabled; production is refused.
     */
    environment: string,
  }): CancelablePromise<ResumeEnvironmentAutomationResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/automation/resume',
      path: {
        'slug': slug,
        'environment': environment,
      },
      errors: {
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
   * List durable environments for a project.
   * @returns ProjectEnvironmentResponse Account-scoped project environments.
   * @throws ApiError
   */
  public static listProjectEnvironments({
    slug,
  }: {
    /**
     * Project slug whose environment registry is addressed.
     */
    slug: string,
  }): CancelablePromise<Array<ProjectEnvironmentResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments',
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
   * Create a durable project environment.
   * When from_environment is supplied, the create is atomic and copies the
   * latest non-secret configuration, runtime variables, and already-sealed
   * customer secrets. Managed PostgreSQL and object-storage bindings receive
   * fresh target-scoped credentials and isolated data by default. Set
   * share_resources to attach fresh credentials to the source resources
   * instead. Provider-issued credential bytes are never copied. Domains,
   * routes, and policies remain application-scoped and are shared.
   *
   * @returns ProjectEnvironmentResponse Project environment created.
   * @throws ApiError
   */
  public static createProjectEnvironment({
    slug,
    requestBody,
  }: {
    /**
     * Project slug whose environment registry is addressed.
     */
    slug: string,
    requestBody: CreateProjectEnvironmentRequest,
  }): CancelablePromise<ProjectEnvironmentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments',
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
   * Inspect one project environment.
   * @returns ProjectEnvironmentResponse Project environment.
   * @throws ApiError
   */
  public static getProjectEnvironment({
    slug,
    environment,
    include,
  }: {
    /**
     * Project slug owning the environment.
     */
    slug: string,
    /**
     * Environment slug.
     */
    environment: string,
    /**
     * Set to `deletion` to also list the databases and buckets that deleting the environment removes.
     */
    include?: 'deletion',
  }): CancelablePromise<ProjectEnvironmentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}',
      path: {
        'slug': slug,
        'environment': environment,
      },
      query: {
        'include': include,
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
   * Update a project's environment protection policy.
   * @returns ProjectEnvironmentResponse Updated project environment.
   * @throws ApiError
   */
  public static updateProjectEnvironment({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project slug owning the environment.
     */
    slug: string,
    /**
     * Environment slug.
     */
    environment: string,
    requestBody: UpdateProjectEnvironmentRequest,
  }): CancelablePromise<ProjectEnvironmentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/projects/{slug}/environments/{environment}',
      path: {
        'slug': slug,
        'environment': environment,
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
        503: `Required portable backup evidence (promotion_backup_evidence_unavailable) or PostgreSQL schema evidence (promotion_postgres_schema_unavailable) is temporarily unavailable.`,
      },
    });
  }
  /**
   * Delete an unused project environment.
   * Deletes only an unprotected, non-production environment that has no
   * live releases. Configuration, approval history, and owned pending or
   * finished asynchronous work are removed atomically. Production, protected
   * environments, and environments still serving a live release return 409.
   * Running work or an unreleased execution reservation returns 409 with
   * code environment_work_busy; wait for completion or claim recovery and
   * retry. Inconsistent work ownership returns environment_work_ownership_conflict
   * without deleting the environment. Cancellation receipts are retained.
   * If managed resources cannot be revoked immediately, cleanup is durably queued and
   * retried; the deleted environment returns 202 while cleanup is pending.
   * With retire_deployments=true the environment's live deployments are
   * superseded and in-flight ones cancelled in the same transaction, so an
   * environment still serving a release can be torn down.
   *
   * @returns any Project environment deleted; managed-resource cleanup is queued for retry.
   * @throws ApiError
   */
  public static deleteProjectEnvironment({
    slug,
    environment,
    idempotencyKey,
    retireDeployments,
  }: {
    /**
     * Project slug owning the environment.
     */
    slug: string,
    /**
     * Environment slug.
     */
    environment: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
    /**
     * Stop and remove the environment's deployments as part of the delete.
     */
    retireDeployments?: boolean,
  }): CancelablePromise<any> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/projects/{slug}/environments/{environment}',
      path: {
        'slug': slug,
        'environment': environment,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      query: {
        'retire_deployments': retireDeployments,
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
   * Branch a project environment.
   * Creates a new environment that copies the parent's configuration and
   * publishes each of the parent's live workloads from its existing build.
   * Nothing starts until a workload is called: its first request starts it
   * cold. Each managed PostgreSQL database the parent binds is copied as of
   * the branch point and bound to the branch with new credentials; while
   * `branch.data` is `pending`, the branch's workloads wait for the copies.
   * The branch is deleted when its time to live ends. Parents that bind
   * managed object storage cannot be branched yet.
   *
   * @returns ProjectEnvironmentResponse The branch exists and its workloads are published.
   * @throws ApiError
   */
  public static createProjectEnvironmentBranch({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns the environment.
     */
    slug: string,
    /**
     * Parent environment to branch from or list branches of.
     */
    environment: string,
    requestBody: CreateProjectEnvironmentBranchRequest,
  }): CancelablePromise<ProjectEnvironmentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/branches',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `The plan's environment branch limit is reached.`,
        404: `code: not_found`,
        409: `Branches are unavailable, the slug is taken, the branch would be too deep, or the parent binds managed object storage.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List the branches of a project environment.
   * @returns ProjectEnvironmentBranchListResponse The environment's direct branches.
   * @throws ApiError
   */
  public static listProjectEnvironmentBranches({
    slug,
    environment,
  }: {
    /**
     * Project that owns the environment.
     */
    slug: string,
    /**
     * Parent environment to branch from or list branches of.
     */
    environment: string,
  }): CancelablePromise<ProjectEnvironmentBranchListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/branches',
      path: {
        'slug': slug,
        'environment': environment,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `Branches are unavailable.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Show an environment branch.
   * Reports the branch's parent, branch point, expiry, data state, the
   * managed PostgreSQL copies it owns, and each workload with its URL in
   * the branch and its deployment there. A workload with no live
   * deployment in the branch reports `starting`.
   *
   * @returns ProjectEnvironmentResponse The branch.
   * @throws ApiError
   */
  public static getProjectEnvironmentBranch({
    slug,
    environment,
  }: {
    /**
     * Project that owns the branch to show.
     */
    slug: string,
    /**
     * The environment branch to show.
     */
    environment: string,
  }): CancelablePromise<ProjectEnvironmentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/branch',
      path: {
        'slug': slug,
        'environment': environment,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `Branches are unavailable, so the branch cannot be shown.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Move an environment branch's expiry.
   * Sets the branch's expiry to now plus `ttl`, earlier or later. A branch
   * lives at most 30 days after its creation, 24 hours on the Free plan; a branch with managed
   * PostgreSQL copies at most 7 days, so its copies stay in the plan's
   * PostgreSQL branch allowance. The copies' expiry moves with the
   * branch. A branch whose data is still being copied cannot be extended
   * until its data is ready.
   *
   * @returns ProjectEnvironmentResponse The branch with its new expiry.
   * @throws ApiError
   */
  public static extendProjectEnvironmentBranch({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project that owns the branch to extend.
     */
    slug: string,
    /**
     * The environment branch to extend.
     */
    environment: string,
    requestBody: ExtendProjectEnvironmentBranchRequest,
  }): CancelablePromise<ProjectEnvironmentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/branch/extend',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `Branches are unavailable, the expiry is past the branch's longest lifetime, or its data is still being copied.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Make an environment branch again from its parent.
   * Deletes the branch and creates it again from its parent with the same
   * slug, egress, private-network mode and time to live. Its workloads
   * are published from the parent's current builds and its data is copied
   * again as of now. Work done in the branch is discarded; its
   * workloads keep their URLs. A branch with branches of its own cannot be
   * reset.
   *
   * @returns ProjectEnvironmentResponse The new branch and its workloads.
   * @throws ApiError
   */
  public static resetProjectEnvironmentBranch({
    slug,
    environment,
  }: {
    /**
     * Project that owns the branch to reset.
     */
    slug: string,
    /**
     * The environment branch to reset.
     */
    environment: string,
  }): CancelablePromise<ProjectEnvironmentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/branch/reset',
      path: {
        'slug': slug,
        'environment': environment,
      },
      errors: {
        401: `code: unauthorized`,
        403: `The caller may not branch the parent.`,
        404: `code: not_found`,
        409: `Branches are unavailable, or the branch has branches of its own.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Get the latest non-secret environment configuration.
   * @returns ProjectEnvironmentConfigResponse Latest immutable configuration version, or the implicit empty configuration.
   * @throws ApiError
   */
  public static getProjectEnvironmentConfig({
    slug,
    environment,
  }: {
    /**
     * Project slug owning the environment configuration.
     */
    slug: string,
    /**
     * Environment slug whose configuration is addressed.
     */
    environment: string,
  }): CancelablePromise<ProjectEnvironmentConfigResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/config',
      path: {
        'slug': slug,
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
   * Append a non-secret environment configuration version.
   * Secret-shaped keys are rejected; sensitive values belong in the secrets surface.
   * @returns ProjectEnvironmentConfigResponse Stored immutable configuration version.
   * @throws ApiError
   */
  public static updateProjectEnvironmentConfig({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project slug owning the environment configuration.
     */
    slug: string,
    /**
     * Environment slug whose configuration is addressed.
     */
    environment: string,
    requestBody: UpdateProjectEnvironmentConfigRequest,
  }): CancelablePromise<ProjectEnvironmentConfigResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/projects/{slug}/environments/{environment}/config',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `expected_version is no longer the latest version (project_environment_config_changed), or Git owns the configuration.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List the secrets shared by every service of a project environment.
   * Metadata only: key, version, sealing key id and value
   * fingerprint. Values are write-only and never returned.
   *
   * @returns ProjectEnvironmentSharedSecretsResponse The environment's shared secrets and the plan's limit.
   * @throws ApiError
   */
  public static listProjectEnvironmentSecrets({
    slug,
    environment,
  }: {
    /**
     * Project slug whose environment shares the listed secrets.
     */
    slug: string,
    /**
     * Environment whose shared secrets are addressed.
     */
    environment: string,
  }): CancelablePromise<ProjectEnvironmentSharedSecretsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/secrets',
      path: {
        'slug': slug,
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
   * Set a secret shared by every service of a project environment.
   * Seals the value for the fleet and stores it once for the environment. Each service receives it at its next boot unless it sets
   * the same key itself; services' snapshots in the environment are
   * invalidated. Platform identity keys are rejected.
   *
   * @returns ProjectEnvironmentSharedSecretResponse The stored secret's metadata.
   * @throws ApiError
   */
  public static setProjectEnvironmentSecret({
    slug,
    environment,
    key,
    requestBody,
  }: {
    /**
     * Project slug whose environment shares the secret.
     */
    slug: string,
    /**
     * Environment whose shared secret is addressed.
     */
    environment: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
    requestBody: SetProjectEnvironmentSharedSecretRequest,
  }): CancelablePromise<ProjectEnvironmentSharedSecretResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/projects/{slug}/environments/{environment}/secrets/{key}',
      path: {
        'slug': slug,
        'environment': environment,
        'key': key,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: plan_limit_project_secrets`,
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
   * Delete a secret shared by a project environment.
   * Services stop receiving it at their next boot.
   * @returns void
   * @throws ApiError
   */
  public static deleteProjectEnvironmentSecret({
    slug,
    environment,
    key,
  }: {
    /**
     * Project slug whose environment shares the secret.
     */
    slug: string,
    /**
     * Environment whose shared secret is addressed.
     */
    environment: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/projects/{slug}/environments/{environment}/secrets/{key}',
      path: {
        'slug': slug,
        'environment': environment,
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
   * Destroy a shared project secret's retained earlier values.
   * Deletes every retained earlier value of a secret shared by a project
   * environment and keeps its current value, so a leaked value can be
   * destroyed after a rotation without removing the key the
   * environment's services still read. A key already removed still has
   * its retained values purged. Services are not restarted and no
   * configuration changes. A key with no earlier values purges nothing.
   *
   * @returns SecretHistoryPurgeResponse How many earlier values of the shared secret were destroyed.
   * @throws ApiError
   */
  public static purgeProjectEnvironmentSecretHistory({
    slug,
    environment,
    key,
  }: {
    /**
     * Project slug whose environment keeps the purged history.
     */
    slug: string,
    /**
     * Environment whose shared secret's history is purged.
     */
    environment: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
  }): CancelablePromise<SecretHistoryPurgeResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/projects/{slug}/environments/{environment}/secrets/{key}/versions',
      path: {
        'slug': slug,
        'environment': environment,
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
   * Replace the value of an existing shared secret.
   * Like PUT, but an unknown key is 404 instead of being created.
   * @returns ProjectEnvironmentSharedSecretResponse The rotated secret's metadata, with its new version.
   * @throws ApiError
   */
  public static rotateProjectEnvironmentSecret({
    slug,
    environment,
    key,
    requestBody,
  }: {
    /**
     * Project slug whose environment shares the rotated secret.
     */
    slug: string,
    /**
     * Environment whose shared secret is rotated.
     */
    environment: string,
    /**
     * Secret key. Must start with a letter; A-Z, 0-9, underscore.
     */
    key: string,
    requestBody: SetProjectEnvironmentSharedSecretRequest,
  }): CancelablePromise<ProjectEnvironmentSharedSecretResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/secrets/{key}/rotate',
      path: {
        'slug': slug,
        'environment': environment,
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
   * Get current live releases for a project environment.
   * Returns one non-secret release record for every project workload.
   * Workloads without a live deployment are returned with
   * `status=not_deployed`. Configuration values and secret material are
   * never included.
   *
   * @returns ProjectEnvironmentReleaseListResponse Current environment release inventory.
   * @throws ApiError
   */
  public static getProjectEnvironmentReleases({
    slug,
    environment,
  }: {
    /**
     * Project slug owning the environment release inventory.
     */
    slug: string,
    /**
     * Environment whose current live releases are requested.
     */
    environment: string,
  }): CancelablePromise<ProjectEnvironmentReleaseListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/releases',
      path: {
        'slug': slug,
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
   * List changes held in a protected environment of a personal project.
   * A protected environment of a personal project holds a developer's or API key's
   * deploy, staged with no traffic, until an owner or admin approves it.
   * Lists the environment's held changes, newest first; a pending change
   * nobody decided before its expiry reads as expired.
   *
   * @returns ListEnvironmentChangesResponse Held changes of the personal project's environment, newest first.
   * @throws ApiError
   */
  public static listProjectEnvironmentChanges({
    slug,
    environment,
    limit,
  }: {
    /**
     * Personal project whose held changes you list.
     */
    slug: string,
    /**
     * Protected environment whose held changes you list.
     */
    environment: string,
    /**
     * Most held changes to return from a personal project, 1 to 200 (default 200).
     */
    limit?: number,
  }): CancelablePromise<ListEnvironmentChangesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/changes',
      path: {
        'slug': slug,
        'environment': environment,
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
      },
    });
  }
  /**
   * Read one change held in a personal project's protected environment.
   * Returns a personal project's held change with its state, requester, decision and review page.
   * @returns EnvironmentChange The personal project's held change.
   * @throws ApiError
   */
  public static getProjectEnvironmentChange({
    slug,
    environment,
    id,
  }: {
    /**
     * Personal project whose held changes you read.
     */
    slug: string,
    /**
     * Protected environment whose held changes you read.
     */
    environment: string,
    /**
     * Id of the personal project's held change to read.
     */
    id: string,
  }): CancelablePromise<EnvironmentChange> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/changes/{id}',
      path: {
        'slug': slug,
        'environment': environment,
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
   * Approve a change held in a personal project.
   * An owner or admin of a personal project approves in person (a session or their own CLI login); organization API keys cannot decide, and nobody decides their own change. Approving a held deploy unlocks its staged release; start it with POST /v1/deployments/{id}/promote, which applies every check a staged release meets when it starts.
   * @returns DecideEnvironmentChangeResponse The personal project's change, approved.
   * @throws ApiError
   */
  public static approveProjectEnvironmentChange({
    slug,
    environment,
    id,
    requestBody,
  }: {
    /**
     * Personal project whose held changes you approve.
     */
    slug: string,
    /**
     * Protected environment whose held changes you approve.
     */
    environment: string,
    /**
     * Id of the personal project's held change to approve.
     */
    id: string,
    requestBody?: DecideEnvironmentChangeRequest,
  }): CancelablePromise<DecideEnvironmentChangeResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/changes/{id}/approve',
      path: {
        'slug': slug,
        'environment': environment,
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
      },
    });
  }
  /**
   * Reject a change held in a personal project.
   * An owner or admin of a personal project rejects from a signed-in session, with a comment saying why. The staged release stays without traffic.
   * @returns DecideEnvironmentChangeResponse The personal project's change, rejectd.
   * @throws ApiError
   */
  public static rejectProjectEnvironmentChange({
    slug,
    environment,
    id,
    requestBody,
  }: {
    /**
     * Personal project whose held changes you reject.
     */
    slug: string,
    /**
     * Protected environment whose held changes you reject.
     */
    environment: string,
    /**
     * Id of the personal project's held change to reject.
     */
    id: string,
    requestBody?: DecideEnvironmentChangeRequest,
  }): CancelablePromise<DecideEnvironmentChangeResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/changes/{id}/reject',
      path: {
        'slug': slug,
        'environment': environment,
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
      },
    });
  }
  /**
   * Get effective state for a project environment.
   * Returns configuration, live releases, non-secret runtime variables,
   * secret fingerprints, and managed binding metadata. Secret plaintext,
   * ciphertext, and sealing-key identifiers are never returned. Resources
   * that remain application-scoped are identified under shared_resources.
   *
   * @returns ProjectEnvironmentStateResponse Effective environment state.
   * @throws ApiError
   */
  public static getProjectEnvironmentState({
    slug,
    environment,
  }: {
    /**
     * Project whose environment state is requested.
     */
    slug: string,
    /**
     * Target environment whose effective state is returned.
     */
    environment: string,
  }): CancelablePromise<ProjectEnvironmentStateResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/state',
      path: {
        'slug': slug,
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
   * Replace a workload's declared-route contract in one environment.
   * Scoped deployment URLs use this contract; the ordinary application hostname retains its application-wide contract.
   * @returns ProjectEnvironmentRoutePolicyResponse Stored environment-owned route contract.
   * @throws ApiError
   */
  public static updateProjectEnvironmentRoutes({
    slug,
    environment,
    workload,
    requestBody,
  }: {
    /**
     * Project owning the environment.
     */
    slug: string,
    /**
     * Registered environment whose route contract is replaced.
     */
    environment: string,
    /**
     * Workload application slug in the project.
     */
    workload: string,
    requestBody: UpdateProjectEnvironmentRoutePolicyRequest,
  }): CancelablePromise<ProjectEnvironmentRoutePolicyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/projects/{slug}/environments/{environment}/workloads/{workload}/routes',
      path: {
        'slug': slug,
        'environment': environment,
        'workload': workload,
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
   * Replace headers and CORS rules for a workload in one environment.
   * An explicit empty list disables inherited headers/CORS rules on the stable environment URL. Other edge-rule kinds and ordinary application hosts are unchanged.
   * @returns ProjectEnvironmentEdgePolicyResponse Stored environment-owned headers/CORS policy.
   * @throws ApiError
   */
  public static updateProjectEnvironmentPolicies({
    slug,
    environment,
    workload,
    requestBody,
  }: {
    /**
     * Project containing the environment-specific edge policy.
     */
    slug: string,
    /**
     * Registered environment whose headers/CORS policy is replaced.
     */
    environment: string,
    /**
     * Workload slug whose environment-specific edge policy is replaced.
     */
    workload: string,
    requestBody: UpdateProjectEnvironmentEdgePolicyRequest,
  }): CancelablePromise<ProjectEnvironmentEdgePolicyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/projects/{slug}/environments/{environment}/workloads/{workload}/policies',
      path: {
        'slug': slug,
        'environment': environment,
        'workload': workload,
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
   * Read a stage workload's complete desired queue configuration.
   * Returns logical definitions and the current workload revision. A missing
   * collection returns 409 environment_queue_collection_unavailable and never
   * inherits production queues. X-Gregale-Workload-Revision identifies the
   * head to use when initializing or replacing the collection.
   * Consumer activation is currently unavailable; saved definitions do not
   * activate delivery or qualify the stage for promotion.
   *
   * @returns ProjectEnvironmentQueueBindingsResponse Complete stage-owned desired queue collection.
   * @throws ApiError
   */
  public static getProjectEnvironmentQueueBindings({
    slug,
    environment,
    workload,
  }: {
    /**
     * Project containing the workload and stage.
     */
    slug: string,
    /**
     * Registered stage. Production is managed through the app queue-bindings API.
     */
    environment: string,
    /**
     * Workload application slug belonging to this project.
     */
    workload: string,
  }): CancelablePromise<ProjectEnvironmentQueueBindingsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/workloads/{workload}/queue-bindings',
      path: {
        'slug': slug,
        'environment': environment,
        'workload': workload,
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
   * Replace a stage workload's complete desired queue configuration.
   * Requires expected_revision to match the complete workload settings head,
   * with zero for an uninitialized workload. An explicit empty bindings list
   * removes all stage definitions. Stale revisions and protected stages
   * return 409, including protected no-op writes. Definitions have logical
   * names and no production consumer IDs. Existing deployments retain their
   * pinned definitions. Consumer activation is currently unavailable.
   *
   * @returns ProjectEnvironmentQueueBindingsResponse Stored desired queue definitions and their workload revision.
   * @throws ApiError
   */
  public static replaceProjectEnvironmentQueueBindings({
    slug,
    environment,
    workload,
    requestBody,
  }: {
    /**
     * Project containing the workload and stage.
     */
    slug: string,
    /**
     * Registered stage. Production is managed through the app queue-bindings API.
     */
    environment: string,
    /**
     * Workload application slug belonging to this project.
     */
    workload: string,
    requestBody: ReplaceProjectEnvironmentQueueBindingsRequest,
  }): CancelablePromise<ProjectEnvironmentQueueBindingsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/projects/{slug}/environments/{environment}/workloads/{workload}/queue-bindings',
      path: {
        'slug': slug,
        'environment': environment,
        'workload': workload,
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
      },
    });
  }
  /**
   * Compare two effective project environments.
   * Compares configuration, releases, runtime variables, secret
   * fingerprints and credential generations, and managed bindings. Secret
   * values are never returned. A secret without a fingerprint is reported
   * as unknown rather than incorrectly reported as equal.
   *
   * @returns ProjectEnvironmentDiffResponse Unified effective-state diff.
   * @throws ApiError
   */
  public static getProjectEnvironmentDiff({
    slug,
    environment,
    from,
  }: {
    /**
     * Project slug whose environments are compared.
     */
    slug: string,
    /**
     * Target environment.
     */
    environment: string,
    /**
     * Source environment being compared with the target environment.
     */
    from: string,
  }): CancelablePromise<ProjectEnvironmentDiffResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/diff',
      path: {
        'slug': slug,
        'environment': environment,
      },
      query: {
        'from': from,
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
   * Compare two environment configuration snapshots.
   * @returns ProjectEnvironmentConfigDiffResponse Stable key-level configuration diff ordered by key.
   * @throws ApiError
   */
  public static getProjectEnvironmentConfigDiff({
    slug,
    environment,
    from,
  }: {
    /**
     * Project slug whose environment configurations are compared.
     */
    slug: string,
    /**
     * Destination environment for the configuration comparison.
     */
    environment: string,
    /**
     * Baseline environment for the configuration snapshot comparison.
     */
    from: string,
  }): CancelablePromise<ProjectEnvironmentConfigDiffResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/config/diff',
      path: {
        'slug': slug,
        'environment': environment,
      },
      query: {
        'from': from,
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
   * List an environment's configuration versions.
   * Each stored configuration version, newest first, with the keys it added, changed or removed. Sealed keys are not configuration and are not listed.
   * @returns ProjectEnvironmentConfigVersionsResponse Configuration versions with their key-level changes.
   * @throws ApiError
   */
  public static listProjectEnvironmentConfigVersions({
    slug,
    environment,
    limit,
  }: {
    /**
     * Project slug whose environment configuration history is listed.
     */
    slug: string,
    /**
     * Environment whose configuration versions are listed.
     */
    environment: string,
    /**
     * Most versions to list, newest first (default 20).
     */
    limit?: number,
  }): CancelablePromise<ProjectEnvironmentConfigVersionsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/config/versions',
      path: {
        'slug': slug,
        'environment': environment,
      },
      query: {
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
   * Request signed-in human review of an exact protected promotion.
   * @returns BrowserPromotionApprovalResponse Private bridge response; credentials must never be returned to an agent.
   * @throws ApiError
   */
  public static requestBrowserPromotionApproval({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project slug for promotion browser approval request.
     */
    slug: string,
    /**
     * Target registered environment slug for promotion browser approval request.
     */
    environment: string,
    requestBody: BrowserPromotionApprovalRequest,
  }): CancelablePromise<BrowserPromotionApprovalResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/approval-requests',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        410: `code: upload_session_expired — the resumable-upload session has been swept by the reaper and cannot be appended to or committed. The CLI is expected to detect this on the first PATCH/COMMIT after expiry and mint a fresh session.`,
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
   * Privately poll a browser-approved promotion; retry returns the same unconsumed credential.
   * @returns ProjectEnvironmentApprovalResponse Existing promotion approval bound to the reviewed plan, after human authorization.
   * @throws ApiError
   */
  public static exchangeBrowserPromotionApproval({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project slug for authorized promotion ticket exchange.
     */
    slug: string,
    /**
     * Target registered environment slug for authorized promotion ticket exchange.
     */
    environment: string,
    requestBody: BrowserPromotionApprovalExchange,
  }): CancelablePromise<ProjectEnvironmentApprovalResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/approval-requests/exchange',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        410: `code: upload_session_expired — the resumable-upload session has been swept by the reaper and cannot be appended to or committed. The CLI is expected to detect this on the first PATCH/COMMIT after expiry and mint a fresh session.`,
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
   * Approve one exact plan for a protected project environment.
   * @returns ProjectEnvironmentApprovalResponse Short-lived approval credential.
   * @throws ApiError
   */
  public static approveProjectEnvironment({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project slug owning the protected environment.
     */
    slug: string,
    /**
     * Protected environment slug to approve.
     */
    environment: string,
    requestBody: CreateProjectEnvironmentApprovalRequest,
  }): CancelablePromise<ProjectEnvironmentApprovalResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/approvals',
      path: {
        'slug': slug,
        'environment': environment,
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
   * Get the lifecycle status of a project environment approval.
   * The raw approval token is never returned by this endpoint.
   * @returns ProjectEnvironmentApprovalStatusResponse Durable approval lifecycle status.
   * @throws ApiError
   */
  public static getProjectEnvironmentApprovalStatus({
    slug,
    environment,
    approval,
  }: {
    /**
     * Project slug owning the approval lookup.
     */
    slug: string,
    /**
     * Protected environment slug containing the approval.
     */
    environment: string,
    /**
     * Durable approval identifier returned when the approval is created.
     */
    approval: string,
  }): CancelablePromise<ProjectEnvironmentApprovalStatusResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/approvals/{approval}',
      path: {
        'slug': slug,
        'environment': environment,
        'approval': approval,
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
   * Preview promotion of live workloads between project environments.
   * Read-only comparison of the source and target environment. The
   * response includes non-secret configuration changes, live deployment
   * identities, target protection state, and an opaque promotion token
   * bound to those identities. It does not create deployments or audit
   * mutations. Configuration remains target-scoped by default;
   * `sync_config=true` opts into applying the source's non-secret
   * configuration snapshot with the release graph, and is blocked unless
   * the target already has an active release graph for atomic cutover.
   * Protected-target promotions from an active source release set also
   * require the latest passing health and smoke qualification, which is
   * bound to that immutable release-set ID and expires after 24 hours.
   * With `verify=true`, the exact GET/HEAD critical probe policy is also
   * captured in the approval identity. The first milestone requires pinned
   * HTTP configuration, a probe for every HTTP workload, at most five probes,
   * and at least 21 minutes of revision retention. With `workers=true`, one
   * existing production push worker participates in the same cutover. Its
   * destination binding and credentials remain unchanged; startup proof and
   * real delivery health gate promotion.
   *
   * @returns ProjectEnvironmentPromotionPreviewResponse Promotion preview and immutable promotion identity.
   * @throws ApiError
   */
  public static getProjectEnvironmentPromotionPreview({
    slug,
    environment,
    from,
    syncConfig = false,
    verify = false,
    migrate = false,
    workers = false,
    postgresSchemaBaselines,
    postgresWriterEvidence,
    postgresWriterSelection,
    postgresWriterQualification,
  }: {
    /**
     * Project slug owning the environment promotion preview.
     */
    slug: string,
    /**
     * Target environment receiving the promotion preview.
     */
    environment: string,
    /**
     * Source environment whose live releases are compared with the target.
     */
    from: string,
    /**
     * Preview, not covered by the beta. Opt in to copying the source's non-secret configuration atomically with the target release graph.
     */
    syncConfig?: boolean,
    /**
     * Preview, not covered by the beta. Require destination HTTP probes before cutover and success; requires snapshot-aware sync_config and qualified operator admission.
     */
    verify?: boolean,
    /**
     * Run exactly one source release command as a backward-compatible destination migration before health probes. Requires sync_config, verify and qualified migration admission. Schema changes remain after code/config rollback.
     */
    migrate?: boolean,
    /**
     * Promote HTTP services and one existing production push worker with coordinated job admission and delivery health. Requires sync_config and verify; migration combinations are unsupported.
     */
    workers?: boolean,
    /**
     * URL-encoded JSON matching ProjectPromotionPostgresSchemaManifest. Requires a matching public schema digest for every destination database before the preview can pass. The verdict contains database IDs and codes. Catalog reads may wake suspended databases.
     */
    postgresSchemaBaselines?: string,
    /**
     * URL-encoded JSON matching ProjectPromotionPostgresWriterEvidence. Checks retained staged writer compatibility for an exact GitHub commit pair in a personal workspace. Requires PostgreSQL read access unless postgres_writer_qualification requests a verdict only.
     */
    postgresWriterEvidence?: string,
    /**
     * Resolve the writer manifest from the current source and destination releases for one workload, tracked PR, and migration. Requires PostgreSQL read access in a personal workspace. Supply either this selection or postgres_writer_evidence.
     */
    postgresWriterSelection?: string,
    /**
     * Return a staged writer verdict for this exact project and environment pair. Use with postgres_writer_evidence and the current passing source qualification. Requires project environment read and qualify scopes in a personal workspace. The preview returns an empty promotion token for this request.
     */
    postgresWriterQualification?: string,
  }): CancelablePromise<ProjectEnvironmentPromotionPreviewResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/promotion-preview',
      path: {
        'slug': slug,
        'environment': environment,
      },
      query: {
        'from': from,
        'sync_config': syncConfig,
        'verify': verify,
        'migrate': migrate,
        'workers': workers,
        'postgres_schema_baselines': postgresSchemaBaselines,
        'postgres_writer_evidence': postgresWriterEvidence,
        'postgres_writer_selection': postgresWriterSelection,
        'postgres_writer_qualification': postgresWriterQualification,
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
   * Preview promotion with destination production secret changes.
   * Read-only, bounded preview containing immutable secret version references
   * from the authenticated release-secrets staging endpoint. Requires MFA,
   * secrets write permission, sync_config, verify, complete HTTP release graphs
   * and production as the destination. Existing application-owned persistent
   * secret keys only; workers, migrations, managed credentials, explicit grants
   * and reload hooks are refused. Each mentioned workload supplies a complete
   * secret map; an empty map removes its serving secrets and omitted workloads
   * inherit production versions. Source secrets are never copied. Approval and
   * execution revalidate the exact versions and destination baseline. New
   * admissions also require qualified operator rollout for the secrets scope.
   *
   * @returns ProjectEnvironmentPromotionPreviewResponse Promotion preview with secret key changes and version references only.
   * @throws ApiError
   */
  public static previewProjectEnvironmentPromotionSecrets({
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Project slug owning the environment promotion preview.
     */
    slug: string,
    /**
     * Target environment receiving the promotion preview.
     */
    environment: string,
    requestBody: ProjectEnvironmentPromotionSecretPreviewRequest,
  }): CancelablePromise<ProjectEnvironmentPromotionPreviewResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/promotion-preview',
      path: {
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        503: `Secret releases or destination verification are unavailable.`,
      },
    });
  }
  /**
   * Execute a guarded promotion between project environments.
   * Revalidates the supplied promotion token against current live
   * deployments and environment configuration before promoting immutable
   * source artifacts. Protected targets also require an approval token
   * issued for that exact promotion. After cutover, the recorded target
   * deployments are compared with the source release. This sends no
   * request to the application; set `verify` in the preview for HTTP
   * health checks. A failed comparison rolls back the promotion. Target
   * configuration remains target-scoped unless the token was created with
   * `sync_config=true`; secrets are never copied from the source environment.
   * A health-gated promotion returns 202 with status=running. A leased worker
   * checks dark candidates in the destination before atomic cutover, then
   * requires fresh post-cutover health. Check the promotion status endpoint
   * for phase, evidence, deadline and any guarded automatic rollback.
   * Excess verified promotions wait durably with health.phase=queued and an
   * admission receipt for at most 15 minutes. Dispatch revalidates the approved
   * intent before preparing workloads and starts a fresh health window.
   * A full waiting queue returns 429 (project_promotion_queue_full) with
   * Retry-After; no operation is accepted and approval remains available.
   * When the preview token contains a reviewed PostgreSQL schema manifest,
   * admission rechecks the current schema. Queued dispatch checks the
   * same manifest before workloads start. Read the schema_receipt in promotion
   * status. Database details require managed PostgreSQL read access. Admission
   * failures include promotion_schema_check and retryable in the Problem.
   *
   * @returns ProjectEnvironmentPromotionResponse Promotion result for each project workload.
   * @throws ApiError
   */
  public static promoteProjectEnvironment({
    slug,
    environment,
    idempotencyKey,
    requestBody,
    environmentPromotionAttemptId,
    environmentPromotionRequestHash,
  }: {
    /**
     * Project slug owning the environment promotion.
     */
    slug: string,
    /**
     * Target environment receiving the promotion.
     */
    environment: string,
    /**
     * Stable key for retrying this promotion without duplicating deployments.
     */
    idempotencyKey: string,
    requestBody: PromoteProjectEnvironmentRequest,
    /**
     * Optional original acceptance attempt. Requires Environment-Promotion-Request-Hash; accepted attempts cannot execute again. Omit both headers for legacy retry behavior.
     */
    environmentPromotionAttemptId?: string,
    /**
     * SHA-256 binding of the reviewed promotion fingerprint and immutable project/source/target environment IDs. Must accompany Environment-Promotion-Attempt-ID.
     */
    environmentPromotionRequestHash?: string,
  }): CancelablePromise<ProjectEnvironmentPromotionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/promote',
      path: {
        'slug': slug,
        'environment': environment,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
        'Environment-Promotion-Attempt-ID': environmentPromotionAttemptId,
        'Environment-Promotion-Request-Hash': environmentPromotionRequestHash,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `Promotion conflicts with current state or the destination's policy, including promotion_backup_required, promotion_backup_policy_changed, and promotion_postgres_schema_needs_review.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Portable backup evidence is unavailable (promotion_backup_evidence_unavailable).`,
      },
    });
  }
  /**
   * List project environment promotion history.
   * Returns newest-first compact promotion history. Use the promotion status endpoint for per-workload checkpoints.
   * @returns ProjectEnvironmentPromotionListResponse Cursor-paginated promotion history.
   * @throws ApiError
   */
  public static listProjectEnvironmentPromotions({
    slug,
    environment,
    before,
    limit = 50,
    from,
    status,
    postgres,
  }: {
    /**
     * Project slug owning the promotion history.
     */
    slug: string,
    /**
     * Target environment whose promotion history is requested.
     */
    environment: string,
    /**
     * Opaque cursor returned as next_before.
     */
    before?: string,
    /**
     * Page size, capped at 100.
     */
    limit?: number,
    /**
     * Restrict history to promotions from this source environment.
     */
    from?: string,
    /**
     * Restrict history to a promotion lifecycle status.
     */
    status?: 'running' | 'succeeded' | 'failed',
    /**
     * Include PostgreSQL capture decisions, saved timeline availability, and notification evidence. Requires account-wide PostgreSQL read access.
     */
    postgres?: boolean,
  }): CancelablePromise<ProjectEnvironmentPromotionListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/promotions',
      path: {
        'slug': slug,
        'environment': environment,
      },
      query: {
        'before': before,
        'limit': limit,
        'from': from,
        'status': status,
        'postgres': postgres,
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
   * Get durable project environment promotion status.
   * Returns the operation status, post-cutover verification result, and non-secret per-workload checkpoints for a promotion.
   * @returns ProjectEnvironmentPromotionStatusResponse Durable promotion status, including post-cutover verification and any automatic rollback.
   * @throws ApiError
   */
  public static getProjectEnvironmentPromotionStatus({
    slug,
    environment,
    promotion,
  }: {
    /**
     * Project slug owning the promotion status operation.
     */
    slug: string,
    /**
     * Target environment associated with the promotion status operation.
     */
    environment: string,
    /**
     * Durable promotion operation identifier.
     */
    promotion: string,
  }): CancelablePromise<ProjectEnvironmentPromotionStatusResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/promotions/{promotion}',
      path: {
        'slug': slug,
        'environment': environment,
        'promotion': promotion,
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
   * Abort an in-progress environment promotion.
   * A durable generation-fenced operator decision. Before cutover, abort preserves destination intent and retires unused candidates. After cutover, abort or recover requires fresh server-owned baseline health and worker startup proof before atomic restoration. Recovery never rebuilds or extends retention. Migration incidents use recover-migration. Identical request replay returns that decision's durable receipt even after a newer decision.
   * @returns ProjectPromotionControl Terminal operator decision acknowledgement.
   * @throws ApiError
   */
  public static abortProjectEnvironmentPromotion({
    slug,
    environment,
    promotion,
    requestBody,
  }: {
    /**
     * Project slug owning the abort request.
     */
    slug: string,
    /**
     * Destination environment of the promotion being aborted.
     */
    environment: string,
    /**
     * Durable promotion identifier to abort.
     */
    promotion: string,
    requestBody: ProjectPromotionControlRequest,
  }): CancelablePromise<ProjectPromotionControl> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/promotions/{promotion}/abort',
      path: {
        'slug': slug,
        'environment': environment,
        'promotion': promotion,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `Stale generation, reused request identity, unsupported phase, or changed destination intent; inspect promotion status.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Retry guarded restoration of a blocked environment promotion.
   * Retry a blocked restoration with a generation-fenced operator decision. Fresh server-owned baseline health and worker startup proof are required before atomic restoration. The retained baseline is reused without rebuilding or extending retention; migration incidents require recover-migration. An identical request replays its original durable receipt even after a newer decision.
   * @returns ProjectPromotionControl Terminal acknowledgement of the restoration recovery decision.
   * @throws ApiError
   */
  public static recoverProjectEnvironmentPromotion({
    slug,
    environment,
    promotion,
    requestBody,
  }: {
    /**
     * Project slug owning the restoration recovery request.
     */
    slug: string,
    /**
     * Destination environment receiving the restored baseline.
     */
    environment: string,
    /**
     * Durable promotion identifier whose blocked restoration is being retried.
     */
    promotion: string,
    requestBody: ProjectPromotionControlRequest,
  }): CancelablePromise<ProjectPromotionControl> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/promotions/{promotion}/recover',
      path: {
        'slug': slug,
        'environment': environment,
        'promotion': promotion,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `Recovery rejected because the inspected generation, request identity, phase or destination intent no longer permits restoration.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Read acceptance of an original environment promotion attempt.
   * Returns immutable admission evidence for the original project, source and target identities. Replacement environments cannot inherit receipts. Promotion completion, per-workload progress and health require separate observations. Missing evidence never proves non-commit. The read never retries a promotion or requires write permission.
   * @returns EnvironmentPromotionReceipt Original promotion acceptance; native completion is not inferred.
   * @throws ApiError
   */
  public static getEnvironmentPromotionReceipt({
    slug,
    environment,
    attemptId,
  }: {
    /**
     * Project containing this original promotion.
     */
    slug: string,
    /**
     * Original promotion destination environment.
     */
    environment: string,
    /**
     * Original opaque promotion attempt.
     */
    attemptId: string,
  }): CancelablePromise<EnvironmentPromotionReceipt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/promotion-attempts/{attempt_id}',
      path: {
        'slug': slug,
        'environment': environment,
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
      },
    });
  }
  /**
   * Read acceptance of an original environment rollback attempt.
   * Returns immutable admission evidence for the original project, source and target identities. Replacement environments cannot inherit receipts. Restoration, per-workload progress and health require separate observations. Missing evidence never proves non-commit. The read never retries a rollback or requires write permission.
   * @returns EnvironmentRollbackReceipt Original rollback acceptance; native restoration is not inferred.
   * @throws ApiError
   */
  public static getEnvironmentRollbackReceipt({
    slug,
    environment,
    promotion,
    attemptId,
  }: {
    /**
     * Project owning the original rollback.
     */
    slug: string,
    /**
     * Original target environment slug.
     */
    environment: string,
    /**
     * Exact original promotion identifier.
     */
    promotion: string,
    /**
     * Original opaque rollback attempt.
     */
    attemptId: string,
  }): CancelablePromise<EnvironmentRollbackReceipt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/environments/{environment}/promotions/{promotion}/rollback-attempts/{attempt_id}',
      path: {
        'slug': slug,
        'environment': environment,
        'promotion': promotion,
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
      },
    });
  }
  /**
   * Roll back a completed or failed project environment promotion.
   * Restores each workload to the target deployment captured before the
   * promotion. Workloads created by the promotion are failed and removed
   * from traffic when there was no prior target. The operation refuses to
   * overwrite a target changed after the promotion and records durable
   * per-workload rollback checkpoints.
   *
   * @returns ProjectEnvironmentPromotionStatusResponse Durable rollback status and per-workload restoration result.
   * @throws ApiError
   */
  public static rollbackProjectEnvironmentPromotion({
    slug,
    environment,
    promotion,
    idempotencyKey,
    environmentRollbackAttemptId,
    environmentRollbackRequestHash,
  }: {
    /**
     * Project slug owning the promotion rollback operation.
     */
    slug: string,
    /**
     * Target environment receiving the promotion rollback.
     */
    environment: string,
    /**
     * Durable promotion operation identifier to roll back.
     */
    promotion: string,
    /**
     * Stable key that makes this rollback replayable without repeating cutover.
     */
    idempotencyKey: string,
    /**
     * Optional original acceptance attempt. Requires Environment-Rollback-Request-Hash; accepted attempts cannot execute again. Omit both headers for legacy retry behavior.
     */
    environmentRollbackAttemptId?: string,
    /**
     * SHA-256 binding of the original promotion ID/hash and immutable project/source/target environment IDs. Must accompany Environment-Rollback-Attempt-ID.
     */
    environmentRollbackRequestHash?: string,
  }): CancelablePromise<ProjectEnvironmentPromotionStatusResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/promotions/{promotion}/rollback',
      path: {
        'slug': slug,
        'environment': environment,
        'promotion': promotion,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
        'Environment-Rollback-Attempt-ID': environmentRollbackAttemptId,
        'Environment-Rollback-Request-Hash': environmentRollbackRequestHash,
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
   * Finish a project environment promotion that stopped part way.
   * Continues a failed promotion, or a running one without progress for
   * two minutes, from its stored record: no promotion token is needed.
   * Services that already serve the promoted build are left as they are.
   * The releases and configuration it was started with must be unchanged.
   * A rolled back promotion, and one with health checks, is refused. A
   * promotion that already succeeded is returned as it is.
   *
   * @returns ProjectEnvironmentPromotionResponse Promotion result with its per-workload status.
   * @throws ApiError
   */
  public static resumeProjectEnvironmentPromotion({
    slug,
    environment,
    promotion,
    idempotencyKey,
  }: {
    /**
     * Project slug owning the promotion to resume.
     */
    slug: string,
    /**
     * Target environment of the promotion to resume.
     */
    environment: string,
    /**
     * Durable promotion operation identifier to resume.
     */
    promotion: string,
    /**
     * Stable key that makes this resume replayable without repeating cutover.
     */
    idempotencyKey: string,
  }): CancelablePromise<ProjectEnvironmentPromotionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/projects/{slug}/environments/{environment}/promotions/{promotion}/resume',
      path: {
        'slug': slug,
        'environment': environment,
        'promotion': promotion,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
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
   * Preview the workloads and related state affected by project deletion.
   * @returns ProjectDeletePreviewResponse Deletion impact. Workloads and their related resources remain live after detachment.
   * @throws ApiError
   */
  public static previewDeleteProject({
    slug,
  }: {
    /**
     * Project slug whose deletion impact should be previewed.
     */
    slug: string,
  }): CancelablePromise<ProjectDeletePreviewResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/projects/{slug}/delete-preview',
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
   * Drop a persisted --exclude row from deployment_scope_exclusions.
   * Operator escape hatch (code-review fix #2) for
   * when a persisted slug no longer exists in the repo
   * (workload was renamed or deleted) and is blocking
   * subsequent deploys via exclude_unknown_slug. Without
   * this endpoint the only option was psql + hand-DELETE;
   * the CLI's `gregale deployments exclude clear
   * --slug=NAME --project-slug=SLUG` calls into here as the
   * operator-grade path. Idempotent — DELETE on no row
   * returns 404 scope_exclusion_not_found so the CLI can
   * render "already clear" without surfacing a hard error.
   *
   * @returns any The exclusion was cleared.
   * @throws ApiError
   */
  public static deleteDeploymentScopeExclusion({
    slug,
    slug2,
  }: {
    /**
     * Project slug (the (account, project) namespace owning the persisted exclusion).
     */
    slug: string,
    /**
     * Excluded workload slug (the app slug persisted via a prior --persist-exclude deploy).
     */
    slug2: string,
  }): CancelablePromise<{
    ok?: boolean;
  }> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/projects/{slug}/exclusions/{slug2}',
      path: {
        'slug': slug,
        'slug2': slug2,
      },
      errors: {
        401: `code: unauthorized`,
        404: `Either the project does not exist or no persisted
        exclusion matches the slug. Both surface as
        scope_exclusion_not_found so the existence of a
        project is not leaked via the operator surface.
        `,
      },
    });
  }
  /**
   * List projects owned by a company organization.
   * @returns ProjectSummaryResponse Projects visible to the current company member.
   * @throws ApiError
   */
  public static listOrgProjects({
    organization,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
  }): CancelablePromise<Array<ProjectSummaryResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects',
      path: {
        'organization': organization,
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
   * Create or apply an organization project from uploaded source.
   * Upload source and project_slug using the existing multipart contract. An adopted organization supplies the new project resource namespace and deployment budget. Database and async-route manifest bindings are rejected before personal services are resolved.
   * @returns ApplyResponse Applied organization project and workload results.
   * @throws ApiError
   */
  public static applyOrgProject({
    organization,
    formData,
    planToken,
    idempotencyKey,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    formData: ProjectApplyRequest,
    /**
     * Plan token returned by the organization source scan; must match the uploaded source and addressed project.
     */
    planToken?: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ApplyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects',
      path: {
        'organization': organization,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      query: {
        'plan_token': planToken,
      },
      formData: formData,
      mediaType: 'multipart/form-data',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: cron_invalid | plan_crons_not_allowed | plan_cron_quota`,
        403: `code: plan_limit_apps | plan_limit_ram | plan_limit_concurrency | plan_min_instances_not_allowed | plan_limit_secrets | plan_cron_quota | app_layer_too_large | image_egress_denied`,
        404: `code: not_found`,
        409: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Inspect an organization project and its workloads.
   * @returns ProjectResponse Company project metadata, exclusions and recovery state.
   * @throws ApiError
   */
  public static getOrgProject({
    organization,
    slug,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
  }): CancelablePromise<ProjectResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}',
      path: {
        'organization': organization,
        'slug': slug,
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
   * Update an organization project production branch.
   * @returns ProjectResponse Updated company project source settings.
   * @throws ApiError
   */
  public static updateOrgProject({
    organization,
    slug,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    requestBody: UpdateProjectRequest,
  }): CancelablePromise<ProjectResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/orgs/{organization}/projects/{slug}',
      path: {
        'organization': organization,
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Delete a company project and detach its workloads.
   * Owners and admins may remove the company project. Its workloads remain live and are detached from the deleted project.
   * @returns void
   * @throws ApiError
   */
  public static deleteOrgProject({
    organization,
    slug,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{organization}/projects/{slug}',
      path: {
        'organization': organization,
        'slug': slug,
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
   * List an organization project environment registry.
   * @returns ProjectEnvironmentResponse Registered environments for this company project.
   * @throws ApiError
   */
  public static listOrgProjectEnvironments({
    organization,
    slug,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
  }): CancelablePromise<Array<ProjectEnvironmentResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments',
      path: {
        'organization': organization,
        'slug': slug,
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
   * Create an empty organization project environment.
   * Developers may create an empty environment. Creating it protected requires an owner or admin. from_environment and full cloning return a conflict until shared resource cloning is supported.
   * @returns ProjectEnvironmentResponse New empty company environment and protection policy.
   * @throws ApiError
   */
  public static createOrgProjectEnvironment({
    organization,
    slug,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    requestBody: CreateProjectEnvironmentRequest,
  }): CancelablePromise<ProjectEnvironmentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments',
      path: {
        'organization': organization,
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
   * Inspect a registered company project environment.
   * @returns ProjectEnvironmentResponse Company environment metadata and current release state.
   * @throws ApiError
   */
  public static getOrgProjectEnvironment({
    organization,
    slug,
    environment,
    include,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    /**
     * Set to `deletion` to also list the databases and buckets that deleting the environment removes.
     */
    include?: 'deletion',
  }): CancelablePromise<ProjectEnvironmentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      query: {
        'include': include,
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
   * Change protection on an organization project environment.
   * @returns ProjectEnvironmentResponse Updated company environment protection settings.
   * @throws ApiError
   */
  public static updateOrgProjectEnvironment({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    requestBody: UpdateProjectEnvironmentRequest,
  }): CancelablePromise<ProjectEnvironmentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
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
        503: `Portable backup evidence is unavailable (promotion_backup_evidence_unavailable) (organization recovery request).`,
      },
    });
  }
  /**
   * Delete an unused company project environment.
   * An owner or admin may delete an unprotected, unused, non-production company environment. Existing release, configuration and resource guards still apply.
   * @returns any Unused company project environment deleted.
   * @throws ApiError
   */
  public static deleteOrgProjectEnvironment({
    organization,
    slug,
    environment,
    idempotencyKey,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<any> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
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
   * Read live workload releases in a company environment.
   * Each company workload contributes non-secret live release metadata. Stable environment URLs become available when a live deployment exists.
   * @returns ProjectEnvironmentReleaseListResponse Non-secret live release metadata for the company environment.
   * @throws ApiError
   */
  public static getOrgProjectEnvironmentReleases({
    organization,
    slug,
    environment,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
  }): CancelablePromise<ProjectEnvironmentReleaseListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/releases',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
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
   * Read effective state for a company project environment.
   * Returns the company environment configuration, live releases, runtime variables and secret metadata without revealing secret values.
   * @returns ProjectEnvironmentStateResponse Effective company configuration, routes and live release references.
   * @throws ApiError
   */
  public static getOrgProjectEnvironmentState({
    organization,
    slug,
    environment,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
  }): CancelablePromise<ProjectEnvironmentStateResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/state',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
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
   * Compare effective state between company project environments.
   * Compares effective company environment configuration, workload releases, variables, secret metadata and declared routes.
   * @returns ProjectEnvironmentDiffResponse Non-secret effective-state differences within the company project.
   * @throws ApiError
   */
  public static getOrgProjectEnvironmentDiff({
    organization,
    slug,
    environment,
    from,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    /**
     * Source environment filter within this company project.
     */
    from: string,
  }): CancelablePromise<ProjectEnvironmentDiffResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/diff',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      query: {
        'from': from,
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
   * Read organization project environment configuration.
   * @returns ProjectEnvironmentConfigResponse Latest immutable non-secret configuration for the company environment.
   * @throws ApiError
   */
  public static getOrgProjectEnvironmentConfig({
    organization,
    slug,
    environment,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
  }): CancelablePromise<ProjectEnvironmentConfigResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/config',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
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
   * Append an organization environment configuration version.
   * Publishes a new immutable company configuration snapshot. Secret-shaped keys are refused; use the reviewed application secret APIs for sensitive values.
   * @returns ProjectEnvironmentConfigResponse Published company environment configuration version and hash.
   * @throws ApiError
   */
  public static updateOrgProjectEnvironmentConfig({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    requestBody: UpdateProjectEnvironmentConfigRequest,
  }): CancelablePromise<ProjectEnvironmentConfigResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/config',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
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
   * Compare company environment configuration snapshots.
   * @returns ProjectEnvironmentConfigDiffResponse Key-level differences between company configuration snapshots.
   * @throws ApiError
   */
  public static getOrgProjectEnvironmentConfigDiff({
    organization,
    slug,
    environment,
    from,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    /**
     * Source environment filter within this company project.
     */
    from: string,
  }): CancelablePromise<ProjectEnvironmentConfigDiffResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/config/diff',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      query: {
        'from': from,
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
   * List a company environment's configuration versions.
   * @returns ProjectEnvironmentConfigVersionsResponse Company configuration versions with their key-level changes.
   * @throws ApiError
   */
  public static listOrgProjectEnvironmentConfigVersions({
    organization,
    slug,
    environment,
    limit,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    /**
     * Most company configuration versions to list, newest first (default 20).
     */
    limit?: number,
  }): CancelablePromise<ProjectEnvironmentConfigVersionsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/config/versions',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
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
      },
    });
  }
  /**
   * Preview promotion between organization project environments.
   * Builds a company promotion plan from current source and target state. Protected target environments require an owner or admin to approve the exact returned plan.
   * @returns ProjectEnvironmentPromotionPreviewResponse Current company promotion plan and its bound preview token.
   * @throws ApiError
   */
  public static getOrgProjectEnvironmentPromotionPreview({
    organization,
    slug,
    environment,
    from,
    syncConfig = false,
    postgresSchemaBaselines,
    postgresWriterEvidence,
    postgresWriterSelection,
    postgresWriterQualification,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    /**
     * Source environment filter within this company project.
     */
    from: string,
    /**
     * Copy non-secret company source configuration together with the target promotion graph.
     */
    syncConfig?: boolean,
    /**
     * URL-encoded JSON matching ProjectPromotionPostgresSchemaManifest. Requires a matching public schema digest for every destination database before the preview can pass. The verdict contains database IDs and codes. Catalog reads may wake suspended databases.
     */
    postgresSchemaBaselines?: string,
    /**
     * URL-encoded JSON matching ProjectPromotionPostgresWriterEvidence. Checks retained staged writer compatibility for an exact GitHub commit pair in a personal workspace. Requires PostgreSQL read access unless postgres_writer_qualification requests a verdict only.
     */
    postgresWriterEvidence?: string,
    /**
     * Resolve the writer manifest from the current source and destination releases for one workload, tracked PR, and migration. Requires PostgreSQL read access in a personal workspace. Supply either this selection or postgres_writer_evidence.
     */
    postgresWriterSelection?: string,
    /**
     * Return a staged writer verdict for this exact project and environment pair. Use with postgres_writer_evidence and the current passing source qualification. Requires project environment read and qualify scopes in a personal workspace. The preview returns an empty promotion token for this request.
     */
    postgresWriterQualification?: string,
  }): CancelablePromise<ProjectEnvironmentPromotionPreviewResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotion-preview',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      query: {
        'from': from,
        'sync_config': syncConfig,
        'postgres_schema_baselines': postgresSchemaBaselines,
        'postgres_writer_evidence': postgresWriterEvidence,
        'postgres_writer_selection': postgresWriterSelection,
        'postgres_writer_qualification': postgresWriterQualification,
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
   * Preview a company promotion with destination production secret changes.
   * Read-only, bounded preview with immutable secret version references, with the same rules as the personal secret preview. Requires MFA, secrets write permission and deployment permission in the organization.
   * @returns ProjectEnvironmentPromotionPreviewResponse Company promotion preview listing secret key changes as version references only.
   * @throws ApiError
   */
  public static previewOrgProjectEnvironmentPromotionSecrets({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    requestBody: ProjectEnvironmentPromotionSecretPreviewRequest,
  }): CancelablePromise<ProjectEnvironmentPromotionPreviewResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotion-preview',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        503: `Company secret releases or destination verification are unavailable.`,
      },
    });
  }
  /**
   * Inspect a protected company environment approval.
   * Reads the company approval lifecycle without returning its raw one-time approval token.
   * @returns ProjectEnvironmentApprovalStatusResponse Lifecycle metadata for a company approval, without its raw token.
   * @throws ApiError
   */
  public static getOrgProjectEnvironmentApprovalStatus({
    organization,
    slug,
    environment,
    approval,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    /**
     * Plan approval UUID belonging to this company project environment.
     */
    approval: string,
  }): CancelablePromise<ProjectEnvironmentApprovalStatusResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/approvals/{approval}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'approval': approval,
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
   * Inspect an organization project promotion operation.
   * Includes the company promotion cutover state, post-cutover verification result and safe workload checkpoints.
   * @returns ProjectEnvironmentPromotionStatusResponse Company promotion status, verification and workload checkpoints.
   * @throws ApiError
   */
  public static getOrgProjectEnvironmentPromotionStatus({
    organization,
    slug,
    environment,
    promotion,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    /**
     * Durable promotion identifier in the company environment history.
     */
    promotion: string,
  }): CancelablePromise<ProjectEnvironmentPromotionStatusResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'promotion': promotion,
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
   * List organization project environment promotions.
   * Returns compact company promotion history. Read a specific promotion operation for its complete workload checkpoints.
   * @returns ProjectEnvironmentPromotionListResponse Newest-first company promotion history with continuation cursor.
   * @throws ApiError
   */
  public static listOrgProjectEnvironmentPromotions({
    organization,
    slug,
    environment,
    before,
    limit = 50,
    from,
    status,
    postgres,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    /**
     * Opaque next_before cursor from this company project history. The value is resolved in the selected project.
     */
    before?: string,
    /**
     * Maximum company history entries returned in one page; capped at 100. The value is resolved in the selected project.
     */
    limit?: number,
    /**
     * Source environment filter within this company project. A slug pattern is validated.
     */
    from?: string,
    /**
     * Promotion lifecycle status to include from the company history.
     */
    status?: 'running' | 'succeeded' | 'failed',
    /**
     * Include PostgreSQL capture decisions, saved timeline availability, and notification evidence. Requires account-wide PostgreSQL read access (organization recovery read).
     */
    postgres?: boolean,
  }): CancelablePromise<ProjectEnvironmentPromotionListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      query: {
        'before': before,
        'limit': limit,
        'from': from,
        'status': status,
        'postgres': postgres,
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
   * Preview deletion of an organization project.
   * @returns ProjectDeletePreviewResponse Company workloads and related state affected by project deletion.
   * @throws ApiError
   */
  public static previewDeleteOrgProject({
    organization,
    slug,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
  }): CancelablePromise<ProjectDeletePreviewResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/delete-preview',
      path: {
        'organization': organization,
        'slug': slug,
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
   * Replace declared routes in a company project environment.
   * The declared contract applies to the company workload environment URLs. The ordinary app hostname keeps its application-wide contract.
   * @returns ProjectEnvironmentRoutePolicyResponse Updated company workload route contract and revision.
   * @throws ApiError
   */
  public static updateOrgProjectEnvironmentRoutes({
    organization,
    slug,
    environment,
    workload,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL. The value is resolved in the selected project.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project. The value is resolved in the selected project.
     */
    environment: string,
    /**
     * Workload name registered in the company project environment.
     */
    workload: string,
    requestBody: UpdateProjectEnvironmentRoutePolicyRequest,
  }): CancelablePromise<ProjectEnvironmentRoutePolicyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/workloads/{workload}/routes',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'workload': workload,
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
   * Remove a persisted company project deployment exclusion.
   * Removes a company workload exclusion saved by a previous persist-exclude deployment so a later source apply can include it again.
   * @returns any Company workload exclusion removed.
   * @throws ApiError
   */
  public static orgProjectDeleteDeploymentScopeExclusion({
    organization,
    slug,
    slug2,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL. The value is resolved in the selected project.
     */
    slug: string,
    /**
     * Company workload app slug whose saved deployment exclusion is removed.
     */
    slug2: string,
  }): CancelablePromise<{
    ok?: boolean;
  }> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{organization}/projects/{slug}/exclusions/{slug2}',
      path: {
        'organization': organization,
        'slug': slug,
        'slug2': slug2,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `The company project or saved workload exclusion was not found; both return scope_exclusion_not_found.`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Preview a company project from a connected repository ref.
   * Fetches the repository at the given ref through the organization's own GitHub installation and runs the same read-only scanner as the company source upload. A member's personal installation is never used; the organization must own its resources and have GitHub connected. Requires the deploy role.
   * @returns PlanResponse Company repository scan, workload partitions and deployment plan.
   * @throws ApiError
   */
  public static scanOrgProjectSourceRef({
    organization,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    requestBody: ProjectSourceRefScanRequest,
  }): CancelablePromise<PlanResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/scan/source-ref',
      path: {
        'organization': organization,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        413: `code: source_too_large`,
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
   * Create an empty company project without a deploy.
   * Creates the project and its protected production environment in the organization. Requires the deploy role. Answers 409 when the slug is taken (project_exists) or the organization holds the most projects it may (project_limit).
   * @returns ProjectResponse The created company project, without workloads.
   * @throws ApiError
   */
  public static createOrgProject({
    organization,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    requestBody: CreateProjectRequest,
  }): CancelablePromise<ProjectResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/create',
      path: {
        'organization': organization,
      },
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Deploy a company project's reviewed source without another upload.
   * Applies the exact archive retained by a company project scan in the same organization. A plan reviewed for a personal project or another organization is refused. The normal scanner and apply admission gates run again; the reviewed source expires after one hour. Requires the deploy role.
   * @returns ApplyResponse Company project applied with per-workload deployment receipts.
   * @throws ApiError
   */
  public static applyCachedOrgProjectPlan({
    organization,
    requestBody,
    deploymentAttemptId,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    requestBody: ApplyCachedProjectPlanRequest,
    /**
     * Durable organization project submission identity. Persist before applying this organization's reviewed plan; after an uncertain response inspect its submission receipt instead of resubmitting.
     */
    deploymentAttemptId?: string,
  }): CancelablePromise<ApplyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/apply-plan',
      path: {
        'organization': organization,
      },
      headers: {
        'Deployment-Attempt-ID': deploymentAttemptId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        403: `The member lacks the deploy role or secret write permission.`,
        409: `The company plan is stale, blocked, or requires environment approval.`,
        410: `The reviewed company source expired or belongs elsewhere; scan again.`,
      },
    });
  }
  /**
   * Build an existing company HTTP project and atomically publish its ready release.
   * The company form of the safe project deploy: candidates receive zero traffic and publish only after every candidate completes readiness. Takes the same release headers, attempt ID and plan token as the personal form. Requires the deploy role.
   * @returns ApplyResponse Accepted company candidate deployments and durable safe release state.
   * @throws ApiError
   */
  public static safeApplyOrgProject({
    organization,
    deploymentAttemptId,
    formData,
    projectReleaseMode,
    planToken,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Durable identity for this company safe project submission.
     */
    deploymentAttemptId: string,
    formData: ProjectApplyRequest,
    /**
     * Safe release mode for the company project; defaults to atomic.
     */
    projectReleaseMode?: 'atomic' | 'atomic-verify' | 'atomic-config-verify' | 'atomic-migrate-verify' | 'atomic-config-migrate-verify' | 'atomic-verify-workers' | 'atomic-config-verify-workers' | 'atomic-migrate-verify-workers' | 'atomic-config-migrate-verify-workers',
    /**
     * Company scan token bound to the safe release baseline.
     */
    planToken?: string,
  }): CancelablePromise<ApplyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/safe-deploy',
      path: {
        'organization': organization,
      },
      headers: {
        'Project-Release-Mode': projectReleaseMode,
        'Deployment-Attempt-ID': deploymentAttemptId,
      },
      query: {
        'plan_token': planToken,
      },
      formData: formData,
      mediaType: 'multipart/form-data',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Stage a local image for one service of an organization project apply.
   * Opens a resumable image-archive upload session for a Compose service of an organization project that `gregale deploy --local-images` supplies from local Docker. Chunks use the /v1/uploads protocol, addressed with `upload_id`. The session cannot be committed on its own: the project apply names it in `local_images` and deploys it. Requires the local_image_deploys capability.
   * @returns UploadStartResponse Staged image upload opened.
   * @throws ApiError
   */
  public static startOrgProjectImageUpload({
    organization,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    requestBody: ProjectImageUploadRequest,
  }): CancelablePromise<UploadStartResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/_image-uploads',
      path: {
        'organization': organization,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Read the offset and state of a staged image upload for an organization project.
   * @returns UploadSessionResponse The staged image upload's state and offset.
   * @throws ApiError
   */
  public static getOrgProjectImageUpload({
    organization,
    uploadId,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * The staged image upload's id, from the response that opened it.
     */
    uploadId: string,
  }): CancelablePromise<UploadSessionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/_image-uploads',
      path: {
        'organization': organization,
      },
      query: {
        'upload_id': uploadId,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Append a chunk to a staged image upload for an organization project.
   * @returns string Chunk appended to the staged image upload.
   * @throws ApiError
   */
  public static appendOrgProjectImageUpload({
    organization,
    uploadId,
    uploadOffset,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * The staged image upload's id, from the response that opened it.
     */
    uploadId: string,
    /**
     * Byte offset of this chunk in the staged image archive; it must equal the server's current offset.
     */
    uploadOffset: number,
    requestBody: Blob,
  }): CancelablePromise<string> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/orgs/{organization}/projects/_image-uploads',
      path: {
        'organization': organization,
      },
      headers: {
        'Upload-Offset': uploadOffset,
      },
      query: {
        'upload_id': uploadId,
      },
      body: requestBody,
      mediaType: 'application/offset+octet-stream',
      responseHeader: 'Upload-Offset',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        404: `code: not_found`,
        409: `code: conflict`,
        410: `code: upload_session_expired — the resumable-upload session has been swept by the reaper and cannot be appended to or committed. The CLI is expected to detect this on the first PATCH/COMMIT after expiry and mint a fresh session.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
      },
    });
  }
  /**
   * Cancel a staged image upload for an organization project.
   * @returns void
   * @throws ApiError
   */
  public static cancelOrgProjectImageUpload({
    organization,
    uploadId,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * The staged image upload's id, from the response that opened it.
     */
    uploadId: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{organization}/projects/_image-uploads',
      path: {
        'organization': organization,
      },
      query: {
        'upload_id': uploadId,
      },
      errors: {
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Preview an organization source upload before applying it.
   * Accepts a source tarball and project_slug without mutating the organization project. Existing projects in a legacy creator namespace must use their project-specific scan URL.
   * @returns PlanResponse Company source scan, workload partitions and deployment plan.
   * @throws ApiError
   */
  public static scanOrgProject({
    organization,
    formData,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    formData: ProjectScanRequest,
  }): CancelablePromise<PlanResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/scan',
      path: {
        'organization': organization,
      },
      formData: formData,
      mediaType: 'multipart/form-data',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: cron_invalid | plan_crons_not_allowed | plan_cron_quota`,
        403: `code: plan_limit_apps | plan_limit_ram | plan_limit_concurrency | plan_min_instances_not_allowed | plan_limit_secrets | plan_cron_quota | app_layer_too_large | image_egress_denied`,
        404: `code: not_found`,
        409: `code: conflict`,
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
   * List changes held in a protected environment of a company project.
   * A protected environment of a company project holds a developer's or API key's
   * deploy, staged with no traffic, until an owner or admin approves it.
   * Lists the environment's held changes, newest first; a pending change
   * nobody decided before its expiry reads as expired.
   *
   * @returns ListEnvironmentChangesResponse Held changes of the company project's environment, newest first.
   * @throws ApiError
   */
  public static listOrgProjectEnvironmentChanges({
    organization,
    slug,
    environment,
    limit,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    /**
     * Most held changes to return from a company project, 1 to 200 (default 200).
     */
    limit?: number,
  }): CancelablePromise<ListEnvironmentChangesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/changes',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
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
      },
    });
  }
  /**
   * Read one change held in a company project's protected environment.
   * Returns a company project's held change with its state, requester, decision and review page.
   * @returns EnvironmentChange The company project's held change.
   * @throws ApiError
   */
  public static getOrgProjectEnvironmentChange({
    organization,
    slug,
    environment,
    id,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    /**
     * Id of the company project's held change to read.
     */
    id: string,
  }): CancelablePromise<EnvironmentChange> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/changes/{id}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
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
   * Approve a change held in a company project.
   * An owner or admin of a company project approves in person (a session or their own CLI login); organization API keys cannot decide, and nobody decides their own change. Approving a held deploy unlocks its staged release; start it with POST /v1/deployments/{id}/promote, which applies every check a staged release meets when it starts.
   * @returns DecideEnvironmentChangeResponse The company project's change, approved.
   * @throws ApiError
   */
  public static approveOrgProjectEnvironmentChange({
    organization,
    slug,
    environment,
    id,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    /**
     * Id of the company project's held change to approve.
     */
    id: string,
    requestBody?: DecideEnvironmentChangeRequest,
  }): CancelablePromise<DecideEnvironmentChangeResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/changes/{id}/approve',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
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
      },
    });
  }
  /**
   * Reject a change held in a company project.
   * An owner or admin of a company project rejects from a signed-in session, with a comment saying why. The staged release stays without traffic.
   * @returns DecideEnvironmentChangeResponse The company project's change, rejectd.
   * @throws ApiError
   */
  public static rejectOrgProjectEnvironmentChange({
    organization,
    slug,
    environment,
    id,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    /**
     * Id of the company project's held change to reject.
     */
    id: string,
    requestBody?: DecideEnvironmentChangeRequest,
  }): CancelablePromise<DecideEnvironmentChangeResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/changes/{id}/reject',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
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
      },
    });
  }
  /**
   * Promote live workloads between company project environments.
   * Revalidates current company source and target state before cutover. A protected target consumes an approval bound to that exact plan. The authenticated teammate is recorded as the deployment actor.
   * @returns ProjectEnvironmentPromotionResponse Durable company promotion result and per-workload deployment references.
   * @throws ApiError
   */
  public static promoteOrgProjectEnvironment({
    organization,
    slug,
    environment,
    idempotencyKey,
    requestBody,
    environmentPromotionAttemptId,
    environmentPromotionRequestHash,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    /**
     * Company operation replay key, partitioned by the authenticated actor and credential.
     */
    idempotencyKey: string,
    requestBody: PromoteProjectEnvironmentRequest,
    /**
     * Optional original acceptance attempt. Requires Environment-Promotion-Request-Hash; accepted attempts cannot execute again. Omit both headers for legacy retry behavior.
     */
    environmentPromotionAttemptId?: string,
    /**
     * SHA-256 binding of the reviewed promotion fingerprint and immutable project/source/target environment IDs. Must accompany Environment-Promotion-Attempt-ID.
     */
    environmentPromotionRequestHash?: string,
  }): CancelablePromise<ProjectEnvironmentPromotionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/promote',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
        'Environment-Promotion-Attempt-ID': environmentPromotionAttemptId,
        'Environment-Promotion-Request-Hash': environmentPromotionRequestHash,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `Promotion conflicts with current state or the destination's policy, including promotion_backup_required and promotion_backup_policy_changed.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Portable backup evidence is unavailable (promotion_backup_evidence_unavailable) (organization promote submit).`,
      },
    });
  }
  /**
   * Read original company environment promotion acceptance.
   * Returns an immutable acceptance receipt within the authenticated company project. Current membership and original source/target identities remain required; replacement environments cannot inherit it. Native progress and workload health require explicit observations. A missing receipt leaves acceptance unresolved, and this read cannot execute a promotion.
   * @returns EnvironmentPromotionReceipt Company-scoped original admission metadata; completion requires separate observation.
   * @throws ApiError
   */
  public static getOrgEnvironmentPromotionReceipt({
    organization,
    slug,
    environment,
    attemptId,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    /**
     * Original opaque promotion attempt.
     */
    attemptId: string,
  }): CancelablePromise<EnvironmentPromotionReceipt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotion-attempts/{attempt_id}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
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
      },
    });
  }
  /**
   * Read original company environment rollback acceptance.
   * Returns an immutable acceptance receipt within the authenticated company project. Current membership and original source/target identities remain required; replacement environments cannot inherit it. Native restoration and workload health require explicit observations. A missing receipt leaves acceptance unresolved, and this read cannot execute a rollback.
   * @returns EnvironmentRollbackReceipt Company-scoped original admission metadata; restoration requires separate observation.
   * @throws ApiError
   */
  public static getOrgEnvironmentRollbackReceipt({
    organization,
    slug,
    environment,
    promotion,
    attemptId,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    /**
     * Original company promotion UUID.
     */
    promotion: string,
    /**
     * Original opaque rollback attempt.
     */
    attemptId: string,
  }): CancelablePromise<EnvironmentRollbackReceipt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/rollback-attempts/{attempt_id}',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'promotion': promotion,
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
      },
    });
  }
  /**
   * Restore company workloads from a recorded promotion.
   * Restores the target deployments captured before this company promotion. Membership and deployment permission are checked before replaying an existing rollback receipt.
   * @returns ProjectEnvironmentPromotionStatusResponse Company rollback result restoring captured target deployments.
   * @throws ApiError
   */
  public static rollbackOrgProjectEnvironmentPromotion({
    organization,
    slug,
    environment,
    promotion,
    idempotencyKey,
    environmentRollbackAttemptId,
    environmentRollbackRequestHash,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    /**
     * Durable promotion identifier in the company environment history.
     */
    promotion: string,
    /**
     * Company operation replay key, partitioned by the authenticated actor and credential.
     */
    idempotencyKey: string,
    /**
     * Optional original acceptance attempt. Requires Environment-Rollback-Request-Hash; accepted attempts cannot execute again. Omit both headers for legacy retry behavior.
     */
    environmentRollbackAttemptId?: string,
    /**
     * SHA-256 binding of the original promotion ID/hash and immutable project/source/target environment IDs. Must accompany Environment-Rollback-Attempt-ID.
     */
    environmentRollbackRequestHash?: string,
  }): CancelablePromise<ProjectEnvironmentPromotionStatusResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/rollback',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'promotion': promotion,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
        'Environment-Rollback-Attempt-ID': environmentRollbackAttemptId,
        'Environment-Rollback-Request-Hash': environmentRollbackRequestHash,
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
   * Finish a company promotion that stopped part way.
   * Continues an interrupted company promotion from its stored record, with the same rules as the personal resume route. Requires deployment permission in the organization.
   * @returns ProjectEnvironmentPromotionResponse Company promotion result with its per-workload status.
   * @throws ApiError
   */
  public static resumeOrgProjectEnvironmentPromotion({
    organization,
    slug,
    environment,
    promotion,
    idempotencyKey,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    /**
     * Durable promotion identifier in the company environment history.
     */
    promotion: string,
    /**
     * Company operation replay key, partitioned by the authenticated actor and credential.
     */
    idempotencyKey: string,
  }): CancelablePromise<ProjectEnvironmentPromotionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/resume',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'promotion': promotion,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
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
   * Abort an in-progress company environment promotion.
   * Generation-fenced operator decision on a company promotion, with the same semantics as the personal abort route. Requires deployment permission in the organization.
   * @returns ProjectPromotionControl Terminal acknowledgement of the company abort decision.
   * @throws ApiError
   */
  public static abortOrgProjectEnvironmentPromotion({
    organization,
    slug,
    environment,
    promotion,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    /**
     * Durable promotion identifier in the company environment history.
     */
    promotion: string,
    requestBody: ProjectPromotionControlRequest,
  }): CancelablePromise<ProjectPromotionControl> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/abort',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'promotion': promotion,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `Company abort refused: the generation, request identity, phase or destination intent changed; inspect the promotion.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Retry guarded restoration of a blocked company environment promotion.
   * Retries a blocked company restoration with fresh baseline health and worker startup proof, like the personal recover route. Requires deployment permission in the organization.
   * @returns ProjectPromotionControl Terminal acknowledgement of the company restoration retry.
   * @throws ApiError
   */
  public static recoverOrgProjectEnvironmentPromotion({
    organization,
    slug,
    environment,
    promotion,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    /**
     * Durable promotion identifier in the company environment history.
     */
    promotion: string,
    requestBody: ProjectPromotionControlRequest,
  }): CancelablePromise<ProjectPromotionControl> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/recover',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'promotion': promotion,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `Company restoration retry refused: the inspected generation, request identity, phase or destination intent no longer allows it.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Replace company environment headers and CORS policy.
   * An owner or admin may replace environment-specific headers and CORS rules. An explicit empty list disables inherited rules on that company environment URL.
   * @returns ProjectEnvironmentEdgePolicyResponse Published company workload headers and CORS revision.
   * @throws ApiError
   */
  public static updateOrgProjectEnvironmentPolicies({
    organization,
    slug,
    environment,
    workload,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL. The value is resolved in the selected project.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project. The value is resolved in the selected project.
     */
    environment: string,
    /**
     * Workload name registered in the company project environment.
     */
    workload: string,
    requestBody: UpdateProjectEnvironmentEdgePolicyRequest,
  }): CancelablePromise<ProjectEnvironmentEdgePolicyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/workloads/{workload}/policies',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'workload': workload,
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
   * Approve an exact protected organization environment plan.
   * @returns ProjectEnvironmentApprovalResponse Company approval receipt and one-time plan-bound token.
   * @throws ApiError
   */
  public static approveOrgProjectEnvironment({
    organization,
    slug,
    environment,
    requestBody,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    /**
     * Registered environment in the addressed organization project.
     */
    environment: string,
    requestBody: CreateProjectEnvironmentApprovalRequest,
  }): CancelablePromise<ProjectEnvironmentApprovalResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/approvals',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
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
   * Preview source for an existing organization project.
   * The uploaded project_slug must match the addressed company project. This preview preserves existing resource IDs and works with legacy creator namespaces after erasure.
   * @returns PlanResponse Deployment preview bound to the addressed company project.
   * @throws ApiError
   */
  public static scanOrgProjectDeployment({
    organization,
    slug,
    formData,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    formData: ProjectScanRequest,
  }): CancelablePromise<PlanResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/scan',
      path: {
        'organization': organization,
        'slug': slug,
      },
      formData: formData,
      mediaType: 'multipart/form-data',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: cron_invalid | plan_crons_not_allowed | plan_cron_quota`,
        403: `code: plan_limit_apps | plan_limit_ram | plan_limit_concurrency | plan_min_instances_not_allowed | plan_limit_secrets | plan_cron_quota | app_layer_too_large | image_egress_denied`,
        404: `code: not_found`,
        409: `code: conflict`,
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
   * Deploy uploaded source to an existing company project.
   * Uses the existing company project resource namespace even after creator erasure. The uploaded slug must match the URL; protected environments require an exact approved plan.
   * @returns ApplyResponse Applied source results in the existing company resource namespace.
   * @throws ApiError
   */
  public static deployOrgProject({
    organization,
    slug,
    formData,
    planToken,
    idempotencyKey,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
    /**
     * Project slug within the organization named in the URL.
     */
    slug: string,
    formData: ProjectApplyRequest,
    /**
     * Plan token returned by the organization source scan; must match the uploaded source and addressed project.
     */
    planToken?: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ApplyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{organization}/projects/{slug}/deploy',
      path: {
        'organization': organization,
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      query: {
        'plan_token': planToken,
      },
      formData: formData,
      mediaType: 'multipart/form-data',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: cron_invalid | plan_crons_not_allowed | plan_cron_quota`,
        403: `code: plan_limit_apps | plan_limit_ram | plan_limit_concurrency | plan_min_instances_not_allowed | plan_limit_secrets | plan_cron_quota | app_layer_too_large | image_egress_denied`,
        404: `code: not_found`,
        409: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Organization queues: Read a stage workload's complete desired queue configuration
   * Organization queues: Read a stage workload's complete desired queue configuration. Owners, admins, developers and viewers can read metadata. Requires current membership and the corresponding credential scope. Mutations require organization billing adoption. IDs, messages, retries and receipts survive creator erasure. Returns logical definitions and the current workload revision. A missing
   * collection returns 409 environment_queue_collection_unavailable and never
   * inherits production queues. X-Gregale-Workload-Revision identifies the
   * head to use when initializing or replacing the collection.
   * Consumer activation is currently unavailable; saved definitions do not
   * activate delivery or qualify the stage for promotion.
   * @returns ProjectEnvironmentQueueBindingsResponse Organization queues: Read a stage workload's complete desired queue configuration. Complete stage-owned desired queue collection.
   * @throws ApiError
   */
  public static getOrgProjectEnvironmentQueueBindings({
    organization,
    slug,
    environment,
    workload,
  }: {
    /**
     * Organization queues: Read a stage workload's complete desired queue configuration. Company owning the application or project.
     */
    organization: string,
    /**
     * Organization queues: Read a stage workload's complete desired queue configuration. Project containing the workload and stage.
     */
    slug: string,
    /**
     * Organization queues: Read a stage workload's complete desired queue configuration. Registered stage. Production is managed through the app queue-bindings API.
     */
    environment: string,
    /**
     * Organization queues: Read a stage workload's complete desired queue configuration. Workload application slug belonging to this project.
     */
    workload: string,
  }): CancelablePromise<ProjectEnvironmentQueueBindingsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/workloads/{workload}/queue-bindings',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'workload': workload,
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
   * Organization queues: Replace a stage workload's complete desired queue configuration
   * Organization queues: Replace a stage workload's complete desired queue configuration. Owners, admins and developers can configure and operate queues. Requires current membership and the corresponding credential scope. Mutations require organization billing adoption. IDs, messages, retries and receipts survive creator erasure. Requires expected_revision to match the complete workload settings head,
   * with zero for an uninitialized workload. An explicit empty bindings list
   * removes all stage definitions. Stale revisions and protected stages
   * return 409, including protected no-op writes. Definitions have logical
   * names and no production consumer IDs. Existing deployments retain their
   * pinned definitions. Consumer activation is currently unavailable.
   * @returns ProjectEnvironmentQueueBindingsResponse Organization queues: Replace a stage workload's complete desired queue configuration. Stored desired queue definitions and their workload revision.
   * @throws ApiError
   */
  public static replaceOrgProjectEnvironmentQueueBindings({
    organization,
    slug,
    environment,
    workload,
    requestBody,
  }: {
    /**
     * Organization queues: Read a stage workload's complete desired queue configuration. Company owning the application or project.
     */
    organization: string,
    /**
     * Organization queues: Read a stage workload's complete desired queue configuration. Project containing the workload and stage.
     */
    slug: string,
    /**
     * Organization queues: Read a stage workload's complete desired queue configuration. Registered stage. Production is managed through the app queue-bindings API.
     */
    environment: string,
    /**
     * Organization queues: Read a stage workload's complete desired queue configuration. Workload application slug belonging to this project.
     */
    workload: string,
    requestBody: ReplaceProjectEnvironmentQueueBindingsRequest,
  }): CancelablePromise<ProjectEnvironmentQueueBindingsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{organization}/projects/{slug}/environments/{environment}/workloads/{workload}/queue-bindings',
      path: {
        'organization': organization,
        'slug': slug,
        'environment': environment,
        'workload': workload,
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
      },
    });
  }
}
