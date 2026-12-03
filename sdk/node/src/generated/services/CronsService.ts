/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AppTaskResponse } from '../models/AppTaskResponse.js';
import type { CreateCronRequest } from '../models/CreateCronRequest.js';
import type { CronResponse } from '../models/CronResponse.js';
import type { FireCronResponse } from '../models/FireCronResponse.js';
import type { LabelChange } from '../models/LabelChange.js';
import type { LabelsResponse } from '../models/LabelsResponse.js';
import type { ListCronRunsResponse } from '../models/ListCronRunsResponse.js';
import type { ListScheduleOccurrencesResponse } from '../models/ListScheduleOccurrencesResponse.js';
import type { Problem } from '../models/Problem.js';
import type { ResourceStatus } from '../models/ResourceStatus.js';
import type { UpdateCronRequest } from '../models/UpdateCronRequest.js';
import type { CancelablePromise } from '../core/CancelablePromise.js';
import { OpenAPI } from '../core/OpenAPI.js';
import { request as __request } from '../core/request.js';
export class CronsService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * List cron triggers.
   * @returns CronResponse Cron triggers on the account, or on the app named by slug.
   * @throws ApiError
   */
  public static listCrons({
    slug,
  }: {
    /**
     * App slug or id. Lists only that app's crons; without it, every cron on the account's apps.
     */
    slug?: string,
  }): CancelablePromise<Array<CronResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/crons',
      query: {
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
   * Create a scheduled HTTP request or deployment command.
   * @returns CronResponse The new schedule.
   * @throws ApiError
   */
  public static createCron({
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Schedule plus exactly one target: an HTTP path or a deployment command. See CreateCronRequest.
     */
    requestBody: CreateCronRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<CronResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/crons',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: cron_invalid | plan_crons_not_allowed | plan_cron_quota`,
        401: `code: unauthorized`,
        402: `code: cron_invalid | plan_crons_not_allowed | plan_cron_quota`,
        403: `code: plan_limit_apps | plan_limit_ram | plan_limit_concurrency | plan_min_instances_not_allowed | plan_limit_secrets | plan_cron_quota | app_layer_too_large | image_egress_denied`,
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
   * Set and remove a cron's labels.
   * Preview (resource-labels capability). Sets and removes labels in one
   * atomic write and returns every label the cron carries after it, with
   * the same rules, codes and audit event as PATCH /v1/apps/{slug}/labels.
   * Requires deploy:write or admin scope and MFA. While the capability is on,
   * GET /v1/crons and GET /v1/crons/{id} include labels, and GET /v1/crons
   * takes ?selector=, a Kubernetes label selector.
   *
   * @returns LabelsResponse The cron's labels after the write.
   * @returns Problem An invalid change, missing sign-in, scope or MFA, a cron this account does not own, the capability turned off, or the rate limit.
   * @throws ApiError
   */
  public static updateCronLabels({
    id,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody: LabelChange,
  }): CancelablePromise<LabelsResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/crons/{id}/labels',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Get one cron trigger.
   * Single-row read for one cron (closure). Backs `gregale crons info <id>` and any dashboard
   * drill-down. The wire shape matches `CronResponse` so SDK
   * clients decode it with the existing struct.
   *
   * @returns CronResponse The cron trigger.
   * @throws ApiError
   */
  public static getCron({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<CronResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/crons/{id}',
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
   * Partial-update a cron.
   * @returns CronResponse The updated cron trigger.
   * @throws ApiError
   */
  public static updateCron({
    id,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * Cron patch — every field is optional. See UpdateCronRequest.
     */
    requestBody: UpdateCronRequest,
  }): CancelablePromise<CronResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/crons/{id}',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: cron_invalid | plan_crons_not_allowed | plan_cron_quota`,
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
   * Delete a cron.
   * @returns void
   * @throws ApiError
   */
  public static deleteCron({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/crons/{id}',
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
   * Read a cron's conditions.
   * Preview (resource-conditions capability). The cron's Ready and
   * LastRunSucceeded conditions, from the cron and its newest run as
   * GET /v1/crons/{id}/runs reports it, and never stored. A disabled cron
   * is terminally not ready; a suspended one is not ready until the
   * suspension clears. LastRunSucceeded describes the newest run, so it
   * is never terminal. Cache-Control no-store.
   *
   * @returns ResourceStatus The cron's conditions.
   * @returns Problem Missing sign-in, read scope or MFA, a cron this account does not own, the capability turned off, or the rate limit.
   * @throws ApiError
   */
  public static getCronStatus({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<ResourceStatus | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/crons/{id}/status',
      path: {
        'id': id,
      },
    });
  }
  /**
   * List recent runs of a cron.
   * Execution history for one cron, newest first. Each row reports
   * when the fire started, how long it took (`duration_ms`,
   * computed server-side), and a normalized `outcome` — so a
   * timeout is distinguishable from a generic failure without
   * parsing `error`.
   *
   * Paginated by `?before=<id>` (the LAST id of the returned
   * slice). Defaults to 10 per page; capped at 100. For a wider,
   * cross-source view use `GET /v1/invocations`.
   *
   * @returns ListCronRunsResponse A page of runs for this cron, newest first.
   * @throws ApiError
   */
  public static listCronRuns({
    id,
    before,
    limit = 10,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * Cursor — return runs older than this run id. Omit for the most recent page.
     */
    before?: string,
    /**
     * Page size; 1-100, default 10.
     */
    limit?: number,
  }): CancelablePromise<ListCronRunsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/crons/{id}/runs',
      path: {
        'id': id,
      },
      query: {
        'before': before,
        'limit': limit,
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
   * List durable scheduled occurrence decisions for a cron.
   * Shows whether each nominal fire ran, was skipped, missed its start deadline, or was coalesced.
   * @returns ListScheduleOccurrencesResponse A newest-first page of durable occurrence outcomes.
   * @throws ApiError
   */
  public static listCronScheduleOccurrences({
    id,
    limit = 50,
    before,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * Maximum number of cron occurrence records to return.
     */
    limit?: number,
    /**
     * Cron occurrence id that starts the next older page.
     */
    before?: string,
  }): CancelablePromise<ListScheduleOccurrencesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/crons/{id}/occurrences',
      path: {
        'id': id,
      },
      query: {
        'limit': limit,
        'before': before,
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
   * Get output and execution details for one command-cron run.
   * Returns the durable app-task receipt for one run belonging to this
   * command cron, including captured stdout/stderr tails, exit status,
   * retry count, and failure details. Use this endpoint on demand so
   * history list pages remain compact. HTTP cron runs and task ids that
   * belong to another cron return 404.
   *
   * @returns AppTaskResponse Detailed command-cron execution receipt.
   * @throws ApiError
   */
  public static getCronCommandRun({
    id,
    runId,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * The task id returned in the cron run history for a command cron.
     */
    runId: string,
  }): CancelablePromise<AppTaskResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/crons/{id}/runs/{run_id}',
      path: {
        'id': id,
        'run_id': runId,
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
   * Request cancellation of one command-cron run.
   * Requests cancellation of one queued or active command-cron run and
   * returns its current durable app-task receipt. A queued run becomes
   * cancelled immediately; an active run records `cancel_requested_at`
   * and is stopped by its worker. Repeating the request is safe. Runs
   * belonging to another cron, HTTP cron runs, and runs owned by another
   * account return the same 404.
   *
   * Scoped to `deploy:write` (or `admin`) and subject to the app-task API
   * capability gate. An optional `Idempotency-Key` replays the stored
   * response for the account/key pair.
   *
   * @returns AppTaskResponse Cancellation accepted; the receipt may remain active while the worker stops.
   * @throws ApiError
   */
  public static cancelCronCommandRun({
    id,
    runId,
    idempotencyKey,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * Command-cron task identifier to cancel.
     */
    runId: string,
    /**
     * Replay token for a duplicate cancellation request.
     */
    idempotencyKey?: string,
  }): CancelablePromise<AppTaskResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/crons/{id}/runs/{run_id}/cancel',
      path: {
        'id': id,
        'run_id': runId,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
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
   * Manually fire a cron now (bypasses the schedule boundary).
   * Inserts a pending row into
   * `cron_fire_now_requests` and emits `db.NotifyCronRunNow`;
   * the scheduler claims the row on the next LISTEN delivery. HTTP crons
   * dispatch through `RunCronNow`; command crons enqueue a task
   * pinned to the current live deployment. Poll the request to
   * obtain its invocation id or command task id.
   *
   * Idempotent: a replay with the same Idempotency-Key returns
   * the stored 202 without enqueuing a second fire.
   *
   * Scoped to `deploy:write` (or `admin`); no new `cron:write`
   * scope is added (decisions 1). The fire does
   * NOT shift `last_fired_at` — the next scheduled boundary is
   * unaffected. For a command cron, its saved command, timeout,
   * output limit, retry policy, skip_if_running behavior, and
   * current live deployment are used; no ad-hoc command may be
   * supplied here.
   *
   * @returns FireCronResponse Fire-now enqueued. The request_id is the durable handle.
   * @throws ApiError
   */
  public static fireCron({
    id,
    idempotencyKey,
  }: {
    /**
     * The cron id (UUID hex, no dashes).
     */
    id: string,
    /**
     * Replay token. A duplicate (account, key) pair returns the
     * stored 202 with the original request id.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<FireCronResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/crons/{id}/run',
      path: {
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `Plan tier does not include cron support (e.g. Free plan).`,
        404: `code: not_found`,
        410: `The cron is disabled.`,
        429: `429 application/problem+json response. Authentication throttling uses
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
