// src/index.ts — public barrel for the Node SDK.
//
// ADR-20261023115741: this default entry exposes generally available and
// beta capabilities only: the client generated from sdk/openapi.yaml (the GA
// and beta subset of api/openapi.yaml, `make sdk-spec`) and the hand-written
// helpers for those capabilities. Preview and internal capabilities are in
// '@gregale/sdk-node/preview' (src/preview.ts), which re-exports everything.
//
// createClient binds these services to private configuration and transport.
// Static service exports and FaaSClient retain their legacy shared state.

export { createClient, type GregaleClient } from './isolated-client.js';
export type { RequestOptions, ResponseInfo, ResponseObserver } from './request-options.js';
export { PaginationError, type PaginationOptions, type DeploymentPagination } from './deployment-pagination.js';
export { WaiterError, type WaiterFailureCode, type WaiterOptions, type WaiterSnapshot, type WaiterProgress, type BuildWaitOptions, type DeploymentWaitOptions, type DeploymentWaiters } from './deployment-waiters.js';

// Generated runtime core, shared with the preview entry.
export {
  ApiError,
  CancelablePromise,
  CancelError,
  OpenAPI,
} from './generated/index.js';
export type { OpenAPIConfig } from './generated/index.js';

// Generated services: one class per OpenAPI tag with a GA or beta operation.
export * from './generated-public/services/index.js';

// Generated models for GA and beta operations.
export type * from './generated-public/models/index.js';

// Hand-written wrapper façade.
export {
  FaaSClient,
  type FaaSClientOptions,
  type RetryPolicy,
  type SdkLogger,
} from './client.js';
// Error sentinels + helpers.
export {
  ErrNotFound,
  ErrUnauthorized,
  ErrRateLimited,
  ErrCapacity,
  problemToError,
  asFaasError,
  isFaasError,
  type FaasError,
  type Problem,
} from './errors.js';
// Idempotency helpers.
export {
  MUTATING_METHODS,
  isMutating,
  mintIdempotencyKey,
  type IdempotencyKey,
} from './idempotency.js';
// SSE streaming helpers.
export { streamSse, parseFrame, type SseEvent } from './sse.js';
// Function config declared next to the handler (ADR-20261107193000).
export {
  defineConfig,
  type FunctionConfig,
  type FunctionBucketEventConfig,
  type FunctionEventTriggerConfig,
  type FunctionHookContext,
  type FunctionQueueBindingConfig,
  type FunctionVolumeConfig,
  type FunctionSnapshotHooks,
  type FunctionWebhookConfig,
} from './function-config.js';
// Request-scoped release propagation for app-to-app calls.
export {
  createGregaleFetch,
  currentGregaleRelease,
  currentGregaleAsyncHop,
  currentGregaleRequestDeadline,
  currentGregaleCustomer,
  tenantHasFeature,
  gregaleReleaseMetaTag,
  gregaleRequestTimeRemainingMs,
  withGregaleReleaseContext,
  withGregaleRequestContext,
  GREGALE_RELEASE_HEADER,
  GREGALE_REVISION_HEADER,
  GREGALE_REQUEST_DEADLINE_HEADER,
  GREGALE_DEADLINE_MS_HEADER,
  GREGALE_PLATFORM_TENANT_FEATURES_HEADER,
  type GregaleRequestHeaders,
  GREGALE_ASYNC_HOP_HEADER,
} from './release-context.js';
// Server-side verification of incoming service-binding identity assertions.
export {
  createServiceCallerVerifier,
  ServiceCallerVerificationError,
  SERVICE_CALLER_ASSERTION_HEADER,
  type ServiceCallerErrorCode,
  type ServiceCallerVerifier,
  type ServiceCallerVerifierOptions,
  type VerifiedServiceCaller,
} from './servicecaller.js';
// Outbound webhook receiver verification (Node-only; not re-exported by ./browser).
export {
  verifyWebhook,
  WebhookVerificationError,
  WEBHOOK_SIGNATURE_HEADER,
  WEBHOOK_PREVIOUS_SIGNATURE_HEADER,
  WEBHOOK_TIMESTAMP_HEADER,
  WEBHOOK_DELIVERY_ID_HEADER,
  DEFAULT_WEBHOOK_TIMESTAMP_TOLERANCE_MS,
  type WebhookHeaders,
  type WebhookVerificationErrorCode,
  type VerifiedWebhook,
  type VerifyWebhookOptions,
} from './webhook.js';
// Opaque login-target signal for opt-in pre-auth abuse observation.
export { preAuthTargetDigest, PRE_AUTH_TARGET_HEADER } from './pre-auth-target.js';

export type { ExecutionPipelineOptions } from './generated-public/models/ExecutionPipelineOptions.js';
export type { ExecutionRetryPolicy } from './generated-public/models/ExecutionRetryPolicy.js';
export type { ExecutionTaskBatch } from './generated-public/models/ExecutionTaskBatch.js';
export type { ExecutionTaskBatchItem } from './generated-public/models/ExecutionTaskBatchItem.js';
export type { ExecutionPipelineResponse } from './generated-public/models/ExecutionPipelineResponse.js';
export type { ExecutionPipelineStepResponse } from './generated-public/models/ExecutionPipelineStepResponse.js';
export type { ExecutionPipelineAttemptResponse } from './generated-public/models/ExecutionPipelineAttemptResponse.js';

export type { CreateManagedExecutionWorkflowRequest } from './generated-public/models/CreateManagedExecutionWorkflowRequest.js';
export type { CreateManagedExecutionWorkflowStep } from './generated-public/models/CreateManagedExecutionWorkflowStep.js';
export type { ManagedExecutionWorkflowResponse } from './generated-public/models/ManagedExecutionWorkflowResponse.js';
export type { ManagedExecutionWorkflowArtifactInput } from './generated-public/models/ManagedExecutionWorkflowArtifactInput.js';

export { SourceUploadError, parseSourceUploadCheckpoint, saveSourceUploadCheckpoint, loadSourceUploadCheckpoint, type SourceUploadCheckpoint, type SourceUploadOptions, type SourceUploadProgress, type SourceUploadStage, type SourceUploadCode, type SourceUploadInput, type SourceUploads } from './source-upload.js';
export { inspectSource, prepareSource, SourcePreparationError, type SourcePreparationCode, type SourcePreparationOptions, type SourcePreparationProgress, type SourceIssue, type SourceEntry, type SourcePlan, type PreparedSource } from './source-preparation.js';
export { SourceDeploymentError, loadSourceDeploymentState, parseSourceDeploymentState, type SourceDeploymentCode, type SourceDeploymentPhase, type SourceDeploymentArchive, type SourceDeploymentState, type SourceDeploymentProgress, type SourceDeploymentOptions, type SourceDeploymentPreparationOptions, type SourceDeploymentWaitOptions, type SourceDeploymentReleaseProgress, type SourceDeploymentInput, type SourceDeploymentResumeInput, type SourceDeploymentResult, type SourceDeployments } from './source-deployment.js';
export { inspectProject, parseProjectPlan, validateProjectPlan, projectDeployOptions, ProjectInspectionError, type ProjectPlan, type ProjectInspectionOptions, type ProjectShape, type ProjectFramework, type ProjectIssue, type ProjectIssueCode, type ProjectInput, type ProjectSetting, type ProjectCandidate, type ProjectGeneratedFile, type ProjectBuild } from './project-inspection.js';

export { parseReviewedProjectPlan, parseProjectApplicationState, loadProjectApplicationState, ProjectWorkflowError, type ReviewedProjectPlan, type ProjectPreviewInput, type ProjectPreviewOptions, type ProjectApplyOptions, type ProjectWorkflowOptions, type ProjectWorkflowCode, type ProjectWorkflowPhase, type ProjectWorkflowProgress, type ProjectApplicationState, type ProjectApplicationResult, type ProjectWorkloadOutcome, type ProjectWorkflows } from './project-workflows.js';
export { parseProjectVerificationTarget, projectVerificationTarget, type VerificationOutcome, type VerificationCode, type VerificationWorkload, type ProjectVerificationTarget, type VerificationCheckResult, type VerificationCheckContext, type VerificationCheck, type VerificationCheckEvidence, type VerificationHealth, type VerificationTimeline, type VerificationWorkloadReport, type ProjectVerificationReport, type ProjectVerificationOptions, type ProjectVerification } from './project-verification.js';
export { JobContract, JobError, prepareJobInput, readJobInput, decodeJobOutput, runLocalJobBatch, runJobTask, localJobStore, type JobCode, type JobSchema, type JobContractSpec, type JobInput, type JobInputBinding, type JobStore, type JobContext, type JobHandler, type JobArtifact, type LocalJobOutcome } from './job-runtime.js';
export { parseJobCheckpoint, type JobCheckpoint, type JobProgress, type JobRunOptions, type JobSubmitOptions, type JobItemOutcome, type TypedJobRun, type TypedJob, type TypedJobs } from './typed-jobs.js';
