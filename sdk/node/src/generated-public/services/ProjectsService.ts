/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AddProjectAppRequest } from '../models/AddProjectAppRequest.js';
import type { ApplyCachedProjectPlanRequest } from '../models/ApplyCachedProjectPlanRequest.js';
import type { ApplyResponse } from '../models/ApplyResponse.js';
import type { AppResponse } from '../models/AppResponse.js';
import type { PlanResponse } from '../models/PlanResponse.js';
import type { ProjectApplyRequest } from '../models/ProjectApplyRequest.js';
import type { ProjectDeletePreviewResponse } from '../models/ProjectDeletePreviewResponse.js';
import type { ProjectDeploymentCheckRequest } from '../models/ProjectDeploymentCheckRequest.js';
import type { ProjectDeploymentReadiness } from '../models/ProjectDeploymentReadiness.js';
import type { ProjectEnvironmentConfigDiffResponse } from '../models/ProjectEnvironmentConfigDiffResponse.js';
import type { ProjectEnvironmentConfigResponse } from '../models/ProjectEnvironmentConfigResponse.js';
import type { ProjectEnvironmentConfigVersionsResponse } from '../models/ProjectEnvironmentConfigVersionsResponse.js';
import type { ProjectEnvironmentSharedSecretResponse } from '../models/ProjectEnvironmentSharedSecretResponse.js';
import type { ProjectEnvironmentSharedSecretsResponse } from '../models/ProjectEnvironmentSharedSecretsResponse.js';
import type { ProjectImageUploadRequest } from '../models/ProjectImageUploadRequest.js';
import type { ProjectMigrationRecoveryRequest } from '../models/ProjectMigrationRecoveryRequest.js';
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
import type { ProtectProjectRollbackDeployRequest } from '../models/ProtectProjectRollbackDeployRequest.js';
import type { SecretHistoryPurgeResponse } from '../models/SecretHistoryPurgeResponse.js';
import type { SetProjectEnvironmentSharedSecretRequest } from '../models/SetProjectEnvironmentSharedSecretRequest.js';
import type { UpdateProjectEnvironmentConfigRequest } from '../models/UpdateProjectEnvironmentConfigRequest.js';
import type { UpdateProjectRequest } from '../models/UpdateProjectRequest.js';
import type { UploadSessionResponse } from '../models/UploadSessionResponse.js';
import type { UploadStartResponse } from '../models/UploadStartResponse.js';
import type { CancelablePromise } from '../../generated/core/CancelablePromise.js';
import { OpenAPI } from '../../generated/core/OpenAPI.js';
import { request as __request } from '../../generated/core/request.js';
export class ProjectsService {
  protected static readonly clientConfig?: typeof OpenAPI;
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
   * (project_workload_name_taken), or the app and the project have
   * different owners (project_app_owner_mismatch). Previews, sandboxes,
   * developer copies and functions are refused with 422
   * (project_app_not_movable). In a project that is linked to a
   * repository or has published a release, the app keeps serving its own
   * deployment until a production release includes it; an installation
   * that does not allow this yet refuses the move with 409
   * (project_app_managed). A move cannot be undone yet. With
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
}
