/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CreateDataAPIInspectionRequest } from '../models/CreateDataAPIInspectionRequest.js';
import type { CreateExecutionArtifactGrantRequest } from '../models/CreateExecutionArtifactGrantRequest.js';
import type { CreateExecutionRequest } from '../models/CreateExecutionRequest.js';
import type { CreateManagedExecutionWorkflowRequest } from '../models/CreateManagedExecutionWorkflowRequest.js';
import type { CreateSandboxesRequest } from '../models/CreateSandboxesRequest.js';
import type { CreateSandboxesResponse } from '../models/CreateSandboxesResponse.js';
import type { CreateSandboxRequest } from '../models/CreateSandboxRequest.js';
import type { DataAPIInspectionResponse } from '../models/DataAPIInspectionResponse.js';
import type { ExecutionArtifactGrantResponse } from '../models/ExecutionArtifactGrantResponse.js';
import type { ExecutionCapabilitiesResponse } from '../models/ExecutionCapabilitiesResponse.js';
import type { ExecutionListResponse } from '../models/ExecutionListResponse.js';
import type { ExecutionResponse } from '../models/ExecutionResponse.js';
import type { ExecutionWorkflowResponse } from '../models/ExecutionWorkflowResponse.js';
import type { ExposeSandboxPortRequest } from '../models/ExposeSandboxPortRequest.js';
import type { ForkSandboxRequest } from '../models/ForkSandboxRequest.js';
import type { ForkSandboxResponse } from '../models/ForkSandboxResponse.js';
import type { ManagedExecutionWorkflowResponse } from '../models/ManagedExecutionWorkflowResponse.js';
import type { PauseSandboxRequest } from '../models/PauseSandboxRequest.js';
import type { ResumeSandboxRequest } from '../models/ResumeSandboxRequest.js';
import type { RevokeExecutionArtifactGrantResponse } from '../models/RevokeExecutionArtifactGrantResponse.js';
import type { Sandbox } from '../models/Sandbox.js';
import type { SandboxDesktopOneCallRunRequest } from '../models/SandboxDesktopOneCallRunRequest.js';
import type { SandboxDesktopRun } from '../models/SandboxDesktopRun.js';
import type { SandboxDesktopRunList } from '../models/SandboxDesktopRunList.js';
import type { SandboxDesktopRunRequest } from '../models/SandboxDesktopRunRequest.js';
import type { SandboxList } from '../models/SandboxList.js';
import type { SandboxPort } from '../models/SandboxPort.js';
import type { SandboxPortList } from '../models/SandboxPortList.js';
import type { SandboxRunList } from '../models/SandboxRunList.js';
import type { SandboxUsage } from '../models/SandboxUsage.js';
import type { UpdateSandboxRequest } from '../models/UpdateSandboxRequest.js';
import type { CancelablePromise } from '../../generated/core/CancelablePromise.js';
import { OpenAPI } from '../../generated/core/OpenAPI.js';
import { request as __request } from '../../generated/core/request.js';
export class RunsService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * Get Runs capabilities and account limits.
   * Returns the authenticated account's Runs admission state, accepted
   * runtimes and profiles, and plan-specific request limits. This describes
   * the control-plane admission contract only; it does not guarantee that
   * a scheduler dispatcher or a profile image is currently available.
   * Requires `apps:read`, `runs:read`, `runs:write`, or `admin`.
   *
   * @returns ExecutionCapabilitiesResponse Runs admission contract and limits for the authenticated account.
   * @throws ApiError
   */
  public static getExecutionCapabilities(): CancelablePromise<ExecutionCapabilitiesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/executions/capabilities',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
      },
    });
  }
  /**
   * List disposable executions.
   * Returns the caller's newest disposable execution receipts, ordered by
   * creation time descending. Runs-only API keys see runs created by their
   * own key family; `admin`, `apps:read`, and `deploy:write` credentials
   * retain account-wide access. Use `status`
   * to narrow the page before applying offset pagination; source and input
   * are never returned. Requires `apps:read`, `runs:read`, `runs:write`, or
   * `admin`.
   *
   * @returns ExecutionListResponse Execution page visible to the authenticated principal.
   * @throws ApiError
   */
  public static listExecutions({
    limit = 50,
    offset,
    status,
    workflowId,
  }: {
    /**
     * Maximum number of execution receipts to return.
     */
    limit?: number,
    /**
     * Number of matching receipts to skip.
     */
    offset?: number,
    /**
     * Return only executions in this lifecycle state.
     */
    status?: 'queued' | 'restoring' | 'running' | 'succeeded' | 'failed' | 'timed_out' | 'out_of_memory' | 'cancelled',
    /**
     * Return only executions carrying this workflow identifier, within the caller's visible key family or account scope.
     */
    workflowId?: string,
  }): CancelablePromise<ExecutionListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/executions',
      query: {
        'limit': limit,
        'offset': offset,
        'status': status,
        'workflow_id': workflowId,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * Execute source in an isolated disposable microVM.
   * Queues one bounded Node.js or Python source execution. Source and
   * input are sealed by the control plane before dispatch; the guest has
   * loopback-only networking and an internal ephemeral scratch filesystem.
   * The VM is always destroyed before a terminal result is persisted.
   * This endpoint is an explicit opt-in on the control plane and may return
   * 501 while the host isolation gate is disabled. Requires `deploy:write`,
   * `runs:write`, or `admin`. A Runs-only key owns the resulting receipt
   * under its stable key-family identity, which is preserved during key
   * rotation. Agent workflow step labels beginning with `gwf:` are unique
   * within the same workflow and key family; retry clients should reload
   * the existing workflow receipt after a 409.
   *
   * @returns ExecutionResponse Execution admitted and queued.
   * @throws ApiError
   */
  public static createExecution({
    requestBody,
    idempotencyKey,
  }: {
    requestBody: CreateExecutionRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ExecutionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/executions',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        409: `An agent workflow step with this workflow ID and step label already has a Run receipt.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Submit a server-managed Runs DAG.
   * Stores a bounded dependency graph encrypted with the host age identity
   * and admits each step as a separate disposable Run after its dependencies
   * succeed. Independent steps may run in parallel up to the submitted
   * workflow limit and the account's concurrent Run limit. Continuation is
   * owned by the control plane and survives CLI disconnects and the API
   * restarts. Source and input are never returned; the encrypted plan is
   * erased when the workflow reaches a terminal state. Requires
   * `runs:write`, `deploy:write`, or `admin` and an enabled Runs control
   * plane with the host age recipient and identity configured. Each account
   * may have at most 16 active managed workflows; terminal workflows
   * release their encrypted plan and queue slot.
   *
   * @returns ManagedExecutionWorkflowResponse Encrypted DAG accepted for control-plane continuation.
   * @throws ApiError
   */
  public static createManagedExecutionWorkflow({
    requestBody,
    idempotencyKey,
  }: {
    requestBody: CreateManagedExecutionWorkflowRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ManagedExecutionWorkflowResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/execution-workflows',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        409: `This workflow identifier already has a different managed plan for the caller's Runs principal.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Get workflow status and usage totals.
   * Aggregates run counts by lifecycle state and host-measured usage for
   * one caller-generated workflow identifier. Runs-only keys see only
   * runs created by their own stable key family; broad credentials retain
   * account-wide visibility. Importing an artifact from another key family
   * does not grant access to that family's run metadata. A server-managed
   * workflow includes its continuation status and admitted step count; a
   * plan can be visible before its first Run is admitted. Requires
   * `apps:read`, `runs:read`, `runs:write`, or `admin`.
   *
   * @returns ExecutionWorkflowResponse Workflow counts and terminal-run usage visible to the authenticated principal.
   * @throws ApiError
   */
  public static getExecutionWorkflow({
    workflowId,
  }: {
    /**
     * Caller-generated identifier shared by runs in one workflow.
     */
    workflowId: string,
  }): CancelablePromise<ExecutionWorkflowResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/execution-workflows/{workflow_id}',
      path: {
        'workflow_id': workflowId,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * Stop pipeline admissions and request cancellation of active Runs.
   * Idempotent for an existing pipeline. Cancellation closes the durable admission fence before responding; the continuation worker cancels admitted Runs and waits for their terminal settlement. Available with writer gates disabled. Runs-only keys are limited to their stable key family. Requires runs:write, deploy:write, or admin.
   * @returns ExecutionWorkflowResponse Pipeline cancellation requested; inspect managed pipeline metadata for completion.
   * @throws ApiError
   */
  public static cancelExecutionPipeline({
    workflowId,
  }: {
    /**
     * Caller-supplied workflow identifier for the pipeline to cancel.
     */
    workflowId: string,
  }): CancelablePromise<ExecutionWorkflowResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/execution-workflows/{workflow_id}/cancel',
      path: {
        'workflow_id': workflowId,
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
   * Get one disposable execution.
   * Runs-only keys can read receipts created by their own key family. `admin` and broad legacy scopes retain account-wide access. Requires `apps:read`, `runs:read`, `runs:write`, or `admin`.
   * @returns ExecutionResponse Current or terminal execution receipt.
   * @throws ApiError
   */
  public static getExecution({
    id,
  }: {
    /**
     * Canonical UUID for a disposable execution.
     */
    id: string,
  }): CancelablePromise<ExecutionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/executions/{id}',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * Cancel one disposable execution.
   * Cancellation is idempotent and destroys a claimed VM during teardown. Runs-only keys can cancel only receipts created by their own key family. Requires `deploy:write`, `runs:write`, or `admin`.
   * @returns ExecutionResponse Execution cancellation requested, or its existing terminal receipt returned.
   * @throws ApiError
   */
  public static cancelExecution({
    id,
    idempotencyKey,
  }: {
    /**
     * Canonical UUID for a disposable execution.
     */
    id: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ExecutionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/executions/{id}',
      path: {
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * Stream disposable execution events.
   * Opens a resumable Server-Sent Events stream for one execution. Event
   * ids are monotonically increasing control-plane cursors; reconnect with
   * `after` or `Last-Event-ID`. The stream emits bounded status, stdout,
   * stderr, and terminal events and closes after the terminal event.
   * When the cursor predates retained events, a gap event with
   * `execution_id` and `through_sequence` precedes the retained events.
   * Complete bounded stdout/stderr remain available in the terminal receipt;
   * `output_truncated` describes the output byte limit, not replay retention.
   * Source, input, host paths, and VM internals are never included.
   * Runs-only keys can stream only receipts created by their own key family.
   * Requires `apps:read`, `runs:read`, `runs:write`, or `admin`.
   *
   * @returns string Resumable execution event stream.
   * @throws ApiError
   */
  public static streamExecutionEvents({
    id,
    after,
    limit = 100,
    lastEventId,
  }: {
    /**
     * Canonical UUID for a disposable execution.
     */
    id: string,
    /**
     * Resume after this event id (exclusive).
     */
    after?: number,
    /**
     * Maximum number of events returned per replay batch.
     */
    limit?: number,
    /**
     * Standard SSE reconnect cursor; `after` takes precedence.
     */
    lastEventId?: number,
  }): CancelablePromise<string> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/executions/{id}/events',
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
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * Share one output artifact with another agent.
   * Creates a single-use, short-lived capability for one named artifact on
   * a successful execution. The creating Runs key must own the source run;
   * account-wide principals may grant any account run. The bearer token is
   * returned once and only its hash is stored. The recipient can stage only
   * these bytes using `artifact_inputs.grant_token`; this does not grant
   * access to the source receipt, events, cancellation, or other artifacts.
   * Requires `runs:write`, `deploy:write`, or `admin`.
   *
   * @returns ExecutionArtifactGrantResponse Capability created. Store the token securely; it is shown only once.
   * @throws ApiError
   */
  public static createExecutionArtifactGrant({
    id,
    requestBody,
  }: {
    /**
     * Canonical UUID for a disposable execution.
     */
    id: string,
    requestBody: CreateExecutionArtifactGrantRequest,
  }): CancelablePromise<ExecutionArtifactGrantResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/executions/{id}/artifact-grants',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        501: `code: not_implemented — this optional capability is not enabled on the serving daemon.`,
      },
    });
  }
  /**
   * Revoke an unredeemed artifact grant.
   * Revokes future use of one artifact capability. A Runs-only key may
   * revoke grants it created; account-wide principals may revoke any
   * account grant. A grant already redeemed cannot be undone, but the
   * recipient's new run retains its own encrypted copy. Revocation remains
   * available when new Runs admission is disabled.
   *
   * @returns RevokeExecutionArtifactGrantResponse Grant revoked or was already revoked.
   * @throws ApiError
   */
  public static revokeExecutionArtifactGrant({
    id,
    idempotencyKey,
  }: {
    /**
     * Canonical UUID for an execution artifact grant.
     */
    id: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<RevokeExecutionArtifactGrantResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/execution-artifact-grants/{id}',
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
      },
    });
  }
  /**
   * Inspect a managed Data API binding from its app deployment.
   * Admits a read-only task pinned to the selected binding and a single
   * current deployment. Requires deployment write and managed PostgreSQL
   * read access. Binding identity stays unknown until evidence is checked.
   *
   * @returns DataAPIInspectionResponse Inspection admitted.
   * @throws ApiError
   */
  public static createDataApiInspection({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateDataAPIInspectionRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<DataAPIInspectionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/data-api-inspections',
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
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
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
      },
    });
  }
  /**
   * Get a point-in-time Data API binding inspection.
   * A verified identity matches the provider's expected target and CA
   * trust at inspection time. It does not establish row authorization.
   *
   * @returns DataAPIInspectionResponse Current inspection status and binding identity.
   * @throws ApiError
   */
  public static getDataApiInspection({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Canonical UUID for a deployment-attached app task.
     */
    id: string,
  }): CancelablePromise<DataAPIInspectionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/data-api-inspections/{id}',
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
   * List sandbox sessions, newest first.
   * @returns SandboxList Sessions without their tokens.
   * @throws ApiError
   */
  public static listSandboxes({
    state,
    name,
    selector,
    before,
    limit = 50,
  }: {
    /**
     * Only sessions in this state.
     */
    state?: 'queued' | 'starting' | 'ready' | 'frozen' | 'pausing' | 'paused' | 'resuming' | 'closed' | 'expired' | 'failed',
    /**
     * Only the open session with this name. Other filters are ignored.
     */
    name?: string,
    /**
     * Only sessions whose labels match this label selector.
     */
    selector?: string,
    /**
     * Return sandbox sessions older than this session ID.
     */
    before?: string,
    /**
     * Items to return in one page.
     */
    limit?: number,
  }): CancelablePromise<SandboxList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/sandboxes',
      query: {
        'state': state,
        'name': name,
        'selector': selector,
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
   * Start a sandbox session.
   * The response holds a session token, so store it safely.
   * @returns Sandbox The open session with this name, when get_or_create is set. It has a new token.
   * @throws ApiError
   */
  public static createSandbox({
    requestBody,
    idempotencyKey,
  }: {
    /**
     * What the session runs and what it can reach.
     */
    requestBody: CreateSandboxRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<Sandbox> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/sandboxes',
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
   * Start several identical sandbox sessions.
   * The plan limits how many sessions one request can start.
   * @returns CreateSandboxesResponse The queued sessions with their tokens.
   * @throws ApiError
   */
  public static createSandboxes({
    requestBody,
    idempotencyKey,
  }: {
    /**
     * The shared settings and the number of sessions.
     */
    requestBody: CreateSandboxesRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<CreateSandboxesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/sandboxes:batch_create',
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
   * Read a sandbox session.
   * A live session comes with a new session token.
   * @returns Sandbox The session.
   * @throws ApiError
   */
  public static getSandbox({
    id,
  }: {
    /**
     * The sandbox session ID.
     */
    id: string,
  }): CancelablePromise<Sandbox> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/sandboxes/{id}',
      path: {
        'id': id,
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
   * Change the timeouts, disk or retention of a sandbox session.
   * @returns Sandbox The session after the change.
   * @throws ApiError
   */
  public static updateSandbox({
    id,
    requestBody,
  }: {
    /**
     * The sandbox session ID.
     */
    id: string,
    /**
     * The settings to change.
     */
    requestBody: UpdateSandboxRequest,
  }): CancelablePromise<Sandbox> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/sandboxes/{id}',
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
   * Close a sandbox session.
   * A running session closes shortly after the response.
   * @returns Sandbox The session that is closing.
   * @throws ApiError
   */
  public static closeSandbox({
    id,
  }: {
    /**
     * The sandbox session ID.
     */
    id: string,
  }): CancelablePromise<Sandbox> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/sandboxes/{id}',
      path: {
        'id': id,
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
   * Pause a persistent sandbox session.
   * @returns Sandbox The session that is pausing.
   * @throws ApiError
   */
  public static pauseSandbox({
    id,
    requestBody,
  }: {
    /**
     * The sandbox session ID.
     */
    id: string,
    /**
     * What to keep.
     */
    requestBody?: PauseSandboxRequest,
  }): CancelablePromise<Sandbox> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/sandboxes/{id}/pause',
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
   * Resume a paused sandbox session.
   * @returns Sandbox The session that is resuming.
   * @throws ApiError
   */
  public static resumeSandbox({
    id,
    requestBody,
  }: {
    /**
     * The sandbox session ID.
     */
    id: string,
    /**
     * Resume options.
     */
    requestBody?: ResumeSandboxRequest,
  }): CancelablePromise<Sandbox> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/sandboxes/{id}/resume',
      path: {
        'id': id,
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
   * Copy a running or paused sandbox session.
   * @returns ForkSandboxResponse The queued copies.
   * @throws ApiError
   */
  public static forkSandbox({
    id,
    requestBody,
  }: {
    /**
     * The sandbox session ID.
     */
    id: string,
    /**
     * The copies to make.
     */
    requestBody: ForkSandboxRequest,
  }): CancelablePromise<ForkSandboxResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/sandboxes/{id}/fork',
      path: {
        'id': id,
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
   * Read what a sandbox session used.
   * @returns SandboxUsage Measured use and its charge.
   * @throws ApiError
   */
  public static getSandboxUsage({
    id,
  }: {
    /**
     * The sandbox session ID.
     */
    id: string,
  }): CancelablePromise<SandboxUsage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/sandboxes/{id}/usage',
      path: {
        'id': id,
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
   * List the exposed ports of a sandbox session.
   * @returns SandboxPortList Ports without preview tokens.
   * @throws ApiError
   */
  public static listSandboxPorts({
    id,
  }: {
    /**
     * The sandbox session ID.
     */
    id: string,
  }): CancelablePromise<SandboxPortList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/sandboxes/{id}/ports',
      path: {
        'id': id,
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
   * Expose a sandbox port at a preview URL.
   * @returns SandboxPort The exposed port.
   * @throws ApiError
   */
  public static exposeSandboxPort({
    id,
    requestBody,
  }: {
    /**
     * The sandbox session ID.
     */
    id: string,
    /**
     * The port and its visibility.
     */
    requestBody: ExposeSandboxPortRequest,
  }): CancelablePromise<SandboxPort> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/sandboxes/{id}/ports',
      path: {
        'id': id,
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
   * Read an exposed sandbox port.
   * @returns SandboxPort The port, with a preview token if it is private and the session is live.
   * @throws ApiError
   */
  public static getSandboxPort({
    id,
    port,
  }: {
    /**
     * The sandbox session ID.
     */
    id: string,
    /**
     * The port number.
     */
    port: number,
  }): CancelablePromise<SandboxPort> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/sandboxes/{id}/ports/{port}',
      path: {
        'id': id,
        'port': port,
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
   * Stop exposing a sandbox port.
   * @returns void
   * @throws ApiError
   */
  public static unexposeSandboxPort({
    id,
    port,
  }: {
    /**
     * The sandbox session ID.
     */
    id: string,
    /**
     * The port number.
     */
    port: number,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/sandboxes/{id}/ports/{port}',
      path: {
        'id': id,
        'port': port,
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
   * List the model-driven runs of one sandbox session.
   * @returns SandboxDesktopRunList Runs without their steps.
   * @throws ApiError
   */
  public static listSandboxSessionRuns({
    id,
  }: {
    /**
     * The sandbox session ID.
     */
    id: string,
  }): CancelablePromise<SandboxDesktopRunList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/sandboxes/{id}/runs',
      path: {
        'id': id,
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
   * Give an open sandbox session a goal.
   * A session works on one goal at a time.
   * @returns SandboxDesktopRun The queued run in this session.
   * @throws ApiError
   */
  public static createSandboxSessionRun({
    id,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * The sandbox session ID.
     */
    id: string,
    /**
     * The goal and the model to use.
     */
    requestBody: SandboxDesktopRunRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<SandboxDesktopRun> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/sandboxes/{id}/runs',
      path: {
        'id': id,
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
   * Read a model-driven run.
   * @returns SandboxDesktopRun The run with its answer.
   * @throws ApiError
   */
  public static getSandboxSessionRun({
    id,
    runId,
    steps,
    wait,
    state,
  }: {
    /**
     * The sandbox session ID.
     */
    id: string,
    /**
     * The run ID.
     */
    runId: string,
    /**
     * Set to 1 to include the model turns in trace.
     */
    steps?: '1',
    /**
     * Wait up to this many seconds for the run to change.
     */
    wait?: number,
    /**
     * The state you last saw. Only used together with wait.
     */
    state?: 'queued' | 'thinking' | 'acting' | 'waiting_for_person' | 'succeeded' | 'failed' | 'cancelled',
  }): CancelablePromise<SandboxDesktopRun> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/sandboxes/{id}/runs/{run_id}',
      path: {
        'id': id,
        'run_id': runId,
      },
      query: {
        'steps': steps,
        'wait': wait,
        'state': state,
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
   * Cancel a model-driven run.
   * @returns SandboxDesktopRun The cancelled run, or a run that had already ended.
   * @throws ApiError
   */
  public static cancelSandboxSessionRun({
    id,
    runId,
  }: {
    /**
     * The sandbox session ID.
     */
    id: string,
    /**
     * The run ID.
     */
    runId: string,
  }): CancelablePromise<SandboxDesktopRun> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/sandboxes/{id}/runs/{run_id}/cancel',
      path: {
        'id': id,
        'run_id': runId,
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
   * List desktop and browser runs from every sandbox session, newest first.
   * Requires access to desktop runs. A browser run has a view.
   * @returns SandboxRunList The runs and the position of the next page.
   * @throws ApiError
   */
  public static listDesktopRuns({
    kind,
    state,
    before,
    limit = 50,
  }: {
    /**
     * Only runs of this kind. Leave it out for both.
     */
    kind?: 'browser' | 'desktop',
    /**
     * Only desktop or browser runs in this state.
     */
    state?: 'queued' | 'thinking' | 'acting' | 'waiting_for_person' | 'succeeded' | 'failed' | 'cancelled',
    /**
     * The next_before of the previous page of runs.
     */
    before?: string,
    /**
     * Items to return in one page.
     */
    limit?: number,
  }): CancelablePromise<SandboxRunList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/desktop-runs',
      query: {
        'kind': kind,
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
   * Open a desktop session and give it a goal.
   * The desktop session closes when the run ends.
   * @returns SandboxDesktopRun The queued desktop run.
   * @throws ApiError
   */
  public static createDesktopRun({
    requestBody,
    idempotencyKey,
  }: {
    /**
     * The goal and the desktop session settings.
     */
    requestBody: SandboxDesktopOneCallRunRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<SandboxDesktopRun> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/desktop-runs',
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
}
