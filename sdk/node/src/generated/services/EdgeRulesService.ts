/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CacheCheckRequest } from '../models/CacheCheckRequest.js';
import type { CacheCheckResult } from '../models/CacheCheckResult.js';
import type { CacheDeployPlan } from '../models/CacheDeployPlan.js';
import type { CacheInspectRequest } from '../models/CacheInspectRequest.js';
import type { CacheInspectResult } from '../models/CacheInspectResult.js';
import type { CacheRefreshGroupRecheckResult } from '../models/CacheRefreshGroupRecheckResult.js';
import type { CacheRefreshReceipt } from '../models/CacheRefreshReceipt.js';
import type { CacheRefreshRecheckRequest } from '../models/CacheRefreshRecheckRequest.js';
import type { CacheRefreshRecheckResult } from '../models/CacheRefreshRecheckResult.js';
import type { CacheRefreshRequest } from '../models/CacheRefreshRequest.js';
import type { CacheRefreshSaveCheckRequest } from '../models/CacheRefreshSaveCheckRequest.js';
import type { CacheRefreshSaveCheckResult } from '../models/CacheRefreshSaveCheckResult.js';
import type { CacheSavedCheck } from '../models/CacheSavedCheck.js';
import type { CacheSavedCheckRequest } from '../models/CacheSavedCheckRequest.js';
import type { CacheSavedCheckVersionRequest } from '../models/CacheSavedCheckVersionRequest.js';
import type { CacheStagingProgress } from '../models/CacheStagingProgress.js';
import type { CacheWakeRefillPause } from '../models/CacheWakeRefillPause.js';
import type { CreateEdgeRuleListRequest } from '../models/CreateEdgeRuleListRequest.js';
import type { CreateEdgeRuleRequest } from '../models/CreateEdgeRuleRequest.js';
import type { DeploymentCachePreflight } from '../models/DeploymentCachePreflight.js';
import type { DeploymentRoutePolicySnapshotResponse } from '../models/DeploymentRoutePolicySnapshotResponse.js';
import type { EdgeAttackModeStatus } from '../models/EdgeAttackModeStatus.js';
import type { EdgeRuleEventsResponse } from '../models/EdgeRuleEventsResponse.js';
import type { EdgeRuleListResponse } from '../models/EdgeRuleListResponse.js';
import type { EdgeRuleRecipeSuggestionsResponse } from '../models/EdgeRuleRecipeSuggestionsResponse.js';
import type { EdgeRuleResponse } from '../models/EdgeRuleResponse.js';
import type { EdgeRuleSetVersionResponse } from '../models/EdgeRuleSetVersionResponse.js';
import type { EdgeRuleStatsResponse } from '../models/EdgeRuleStatsResponse.js';
import type { EdgeWAFEmergencyAppResponse } from '../models/EdgeWAFEmergencyAppResponse.js';
import type { EdgeWAFExclusionsRequest } from '../models/EdgeWAFExclusionsRequest.js';
import type { EdgeWAFReviewResponse } from '../models/EdgeWAFReviewResponse.js';
import type { EnableEdgeAttackModeRequest } from '../models/EnableEdgeAttackModeRequest.js';
import type { ListEdgeRuleListsResponse } from '../models/ListEdgeRuleListsResponse.js';
import type { RetryDeploymentCacheRefreshRequest } from '../models/RetryDeploymentCacheRefreshRequest.js';
import type { RollbackEdgeRulesRequest } from '../models/RollbackEdgeRulesRequest.js';
import type { StartDeploymentCacheCandidateRequest } from '../models/StartDeploymentCacheCandidateRequest.js';
import type { ThrottleSuggestionsResponse } from '../models/ThrottleSuggestionsResponse.js';
import type { UpdateEdgeRuleListRequest } from '../models/UpdateEdgeRuleListRequest.js';
import type { UpdateEdgeRuleRequest } from '../models/UpdateEdgeRuleRequest.js';
import type { CancelablePromise } from '../core/CancelablePromise.js';
import { OpenAPI } from '../core/OpenAPI.js';
import { request as __request } from '../core/request.js';
export class EdgeRulesService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * Read an app's attack mode.
   * @returns EdgeAttackModeStatus The app's attack mode.
   * @throws ApiError
   */
  public static getAppEdgeAttackMode({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<EdgeAttackModeStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/edge-protection/attack-mode',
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
   * Switch attack mode on, or extend it.
   * Challenges every request to every host of the app until it ends. Available on every plan, outside the plan's
   * edge-rule quotas. The response returns once the serving gateways
   * have applied it; `X-Faas-Edge-Rules-State: converging` with 503 means it
   * was saved but not yet acknowledged. An empty body applies the
   * default duration of one hour.
   *
   * @returns EdgeAttackModeStatus Attack mode is on.
   * @throws ApiError
   */
  public static enableAppEdgeAttackMode({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody?: EnableEdgeAttackModeRequest,
  }): CancelablePromise<EdgeAttackModeStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/edge-protection/attack-mode',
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
   * Switch attack mode off.
   * Removes the attack-mode rule. Succeeds when attack mode is already off.
   * @returns EdgeAttackModeStatus Attack mode is off.
   * @throws ApiError
   */
  public static disableAppEdgeAttackMode({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<EdgeAttackModeStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/edge-protection/attack-mode',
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
   * Read the gateway policy captured with a deployment.
   * Returns the immutable edge-rule set captured atomically when this
   * deployment first became live. Rules use the same owner-scoped shape as
   * the current app edge-rule endpoint. Older deployments without a
   * snapshot return 404 so callers can report historical policy as unknown.
   *
   * @returns DeploymentRoutePolicySnapshotResponse Captured gateway route policy and fingerprint.
   * @throws ApiError
   */
  public static getDeploymentRoutePolicySnapshot({
    slug,
    deployment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the deployment whose gateway policy snapshot is requested.
     */
    deployment: string,
  }): CancelablePromise<DeploymentRoutePolicySnapshotResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployments/{deployment}/route-policy',
      path: {
        'slug': slug,
        'deployment': deployment,
      },
      errors: {
        401: `code: unauthorized`,
        404: `Deployment is not owned by the caller or has no captured route policy.`,
      },
    });
  }
  /**
   * List every edge rule owned by the caller.
   * Account-wide listing. The dashboard overview pane uses this;
   * the CLI uses it for `gregale edge-rules list`. Free plans only
   * see rule kinds their plan unlocks — the server still lists
   * them.
   *
   * @returns EdgeRuleResponse Every edge rule owned by the caller.
   * @throws ApiError
   */
  public static listEdgeRules(): CancelablePromise<Array<EdgeRuleResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/edge-rules',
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
   * List the account's reusable edge-rule lists.
   * Items are omitted here; fetch one list for its items.
   * referenced_by names the rules whose match conditions use the list.
   *
   * @returns ListEdgeRuleListsResponse The account's lists, by name.
   * @throws ApiError
   */
  public static listEdgeRuleLists(): CancelablePromise<ListEdgeRuleListsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/edge-rule-lists',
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
   * Create a reusable edge-rule list.
   * Items are validated for the list kind and stored
   * canonicalized, deduplicated and sorted. Lists per account and items
   * per list are plan limits.
   *
   * @returns EdgeRuleListResponse The created list.
   * @throws ApiError
   */
  public static createEdgeRuleList({
    requestBody,
  }: {
    requestBody: CreateEdgeRuleListRequest,
  }): CancelablePromise<EdgeRuleListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/edge-rule-lists',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: plan_limit_edge_rule_lists | plan_limit_edge_rule_list_items`,
        409: `code: edge_rule_list_exists`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Get one edge-rule list with its items.
   * @returns EdgeRuleListResponse The list.
   * @throws ApiError
   */
  public static getEdgeRuleList({
    name,
  }: {
    /**
     * Edge-rule list name, unique within the account.
     */
    name: string,
  }): CancelablePromise<EdgeRuleListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/edge-rule-lists/{name}',
      path: {
        'name': name,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: edge_rule_list_not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Edit an edge-rule list.
   * `items` replaces the list; `add` and `remove` edit it in place
   * (remove applies after add) and cannot be combined with `items`.
   * Gateways pick up the change for every referencing rule within a few
   * seconds; no rule-set version is recorded.
   *
   * @returns EdgeRuleListResponse The updated list.
   * @throws ApiError
   */
  public static updateEdgeRuleList({
    name,
    requestBody,
  }: {
    /**
     * Edge-rule list name, unique within the account.
     */
    name: string,
    requestBody: UpdateEdgeRuleListRequest,
  }): CancelablePromise<EdgeRuleListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/edge-rule-lists/{name}',
      path: {
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: plan_limit_edge_rule_list_items`,
        404: `code: edge_rule_list_not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Delete an unreferenced edge-rule list.
   * @returns void
   * @throws ApiError
   */
  public static deleteEdgeRuleList({
    name,
  }: {
    /**
     * Edge-rule list name, unique within the account.
     */
    name: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/edge-rule-lists/{name}',
      path: {
        'name': name,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: edge_rule_list_not_found`,
        409: `code: edge_rule_list_in_use (rules still reference the list)`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List every edge rule bound to one app.
   * @returns EdgeRuleResponse Edge rules for this app, ordered by priority ASC.
   * @throws ApiError
   */
  public static listEdgeRulesForApp({
    slug,
    covering = false,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * When true, also return the rules written on the account's other
     * apps with the same owner whose host pattern (anything but `@app`)
     * can cover this app's hosts. The gateway applies those to this
     * app's hosts too. Each rule carries its own `app_id`; the ETag
     * stays this app's rule set.
     *
     */
    covering?: boolean,
  }): CancelablePromise<Array<EdgeRuleResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/edge-rules',
      path: {
        'slug': slug,
      },
      query: {
        'covering': covering,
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
   * Create an edge rule on an app.
   * Kind is one of route, rewrite, redirect, headers, cors, jwt, ip,
   * validate, limit, maintenance, geo, throttle, budget, cache, respond,
   * retry, circuit_breaker, async, waf and challenge. `action` is the
   * kind's action object (the EdgeRule*Action schemas). jwt, ip and async
   * return 402 plan_edge_rule_kind_not_allowed on Free; a kind past its
   * per-app quota returns 403 plan_edge_rule_kind_quota_reached, the per-app
   * total 403 plan_limit_edge_rules, and a kind not enabled for the account
   * 403 capability_not_released. Reference:
   * https://gregale.dev/docs/edge-rules
   *
   * @returns EdgeRuleResponse Rule created.
   * @throws ApiError
   */
  public static createEdgeRule({
    slug,
    requestBody,
    ifMatch,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateEdgeRuleRequest,
    /**
     * Optional edge-rule set version (the ETag of the app's rule listing). The mutation is refused with 412 when it is no longer the app's latest version.
     */
    ifMatch?: string,
  }): CancelablePromise<EdgeRuleResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/edge-rules',
      path: {
        'slug': slug,
      },
      headers: {
        'If-Match': ifMatch,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `Plan-kind or per-app quota rejected the rule.`,
        404: `code: not_found`,
        409: `code: edge_rule_conflict — duplicate or overlapping rule state rejected.`,
        412: `If-Match no longer names the app's latest edge-rule set version (edge_rules_version_mismatch). The response ETag carries the current version.`,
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
   * Test the live response cache for an enabled rule.
   * Sends one anonymous GET or HEAD through Gregale's gateway. A miss
   * can reach or wake the app. The response includes only the upstream
   * HTTP status and the cache decision for the selected rule when
   * confirmed. Redirects are returned without following them.
   *
   * @returns CacheCheckResult Cache check result, including results with no confirmed cache decision.
   * @throws ApiError
   */
  public static checkEdgeRuleCache({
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
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody: CacheCheckRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<CacheCheckResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/edge-rules/{id}/cache-check',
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
        502: `The gateway request failed.`,
        503: `Live checks are unavailable on this installation.`,
      },
    });
  }
  /**
   * Inspect the anonymous GET cache entry without waking the app.
   * Reports metadata for one production URL on one gateway. It neither sends a request to the app nor fills or refreshes the cache.
   * @returns CacheInspectResult Cache entry state and metadata, or the reason it could not be checked.
   * @throws ApiError
   */
  public static inspectEdgeRuleCache({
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
    requestBody: CacheInspectRequest,
  }): CancelablePromise<CacheInspectResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/edge-rules/{id}/cache-inspect',
      path: {
        'slug': slug,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List the app's saved cache checks.
   * @returns CacheSavedCheck Saved URLs and their latest recorded run.
   * @throws ApiError
   */
  public static listCacheSavedChecks({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<Array<CacheSavedCheck>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/cache-saved-checks',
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
   * Save a public GET cache inspection.
   * An app can save up to ten checks. Saving the same rule and URL returns the existing check.
   * @returns CacheSavedCheck The saved check.
   * @throws ApiError
   */
  public static createCacheSavedCheck({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CacheSavedCheckRequest,
  }): CancelablePromise<CacheSavedCheck> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/cache-saved-checks',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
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
   * Rerun a saved URL inspection while the app stays parked.
   * Revalidates the hostname and rule, reads cache metadata, and records the latest observation. Set all_gateways to inspect the serving gateway roster.
   * @returns CacheSavedCheck The saved check with its latest result.
   * @throws ApiError
   */
  public static runCacheSavedCheck({
    slug,
    checkId,
    allGateways = false,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * ID of the saved check to run.
     */
    checkId: string,
    /**
     * Inspect the URL across serving gateways.
     */
    allGateways?: boolean,
  }): CancelablePromise<CacheSavedCheck> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/cache-saved-checks/{check_id}/run',
      path: {
        'slug': slug,
        'check_id': checkId,
      },
      query: {
        'all_gateways': allGateways,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Set the expected content version for a saved cache check.
   * @returns CacheSavedCheck The saved check and its current expected content version.
   * @throws ApiError
   */
  public static setCacheSavedCheckVersion({
    slug,
    checkId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * ID of the saved check to update or delete.
     */
    checkId: string,
    requestBody: CacheSavedCheckVersionRequest,
  }): CancelablePromise<CacheSavedCheck> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/apps/{slug}/cache-saved-checks/{check_id}',
      path: {
        'slug': slug,
        'check_id': checkId,
      },
      body: requestBody,
      mediaType: 'application/json',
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Remove a saved cache check.
   * @returns void
   * @throws ApiError
   */
  public static deleteCacheSavedCheck({
    slug,
    checkId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * ID of the saved check to update or delete.
     */
    checkId: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/cache-saved-checks/{check_id}',
      path: {
        'slug': slug,
        'check_id': checkId,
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
   * Read the app's automatic cache refresh plan.
   * @returns CacheDeployPlan Saved production refresh plan or a disabled plan.
   * @throws ApiError
   */
  public static getCacheDeployPlan({
    slug,
    refillImpactRuleId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Compare two 24-hour windows around the current after-wake pause for this rule.
     */
    refillImpactRuleId?: string,
  }): CancelablePromise<CacheDeployPlan> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/cache-refresh-plan',
      path: {
        'slug': slug,
      },
      query: {
        'refill_impact_rule_id': refillImpactRuleId,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Save or disable automatic cache refresh after a production cutover.
   * Saves one group for future full production cutovers. A refresh uses the promoted deployment and only wakes it if allow_wake is enabled.
   * @returns CacheDeployPlan Saved production refresh plan.
   * @throws ApiError
   */
  public static setCacheDeployPlan({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CacheDeployPlan,
  }): CancelablePromise<CacheDeployPlan> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/cache-refresh-plan',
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
   * Pause or resume after-wake refill for one route in the production cache plan.
   * @returns CacheDeployPlan The updated after-wake control and production cache plan.
   * @throws ApiError
   */
  public static setCacheWakeRefillPause({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CacheWakeRefillPause,
  }): CancelablePromise<CacheDeployPlan> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/apps/{slug}/cache-refresh-plan',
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
   * Check whether the saved cache routes are eligible on a production candidate.
   * Runs anonymous GET checks against an already-running replica of the selected zero-traffic candidate or active production canary with final-step cache preparation enabled. Canary checks update the release’s advisory route results without waking the app or publishing responses.
   * @returns DeploymentCachePreflight Advisory results for the candidate and saved cache refresh plan.
   * @throws ApiError
   */
  public static checkDeploymentCache({
    slug,
    deployment,
    planVersion,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The running deployment whose saved cache routes will be checked.
     */
    deployment: string,
    /**
     * Require this saved production cache plan version for the check.
     */
    planVersion?: string,
  }): CancelablePromise<DeploymentCachePreflight> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployments/{deployment}/cache-preflight',
      path: {
        'slug': slug,
        'deployment': deployment,
      },
      query: {
        'plan_version': planVersion,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Start a production cache candidate and wait for a ready instance.
   * Explicitly starts the selected zero-traffic candidate when necessary. Starting a candidate may use billable compute. Follow a successful start with the cache check using the same plan version.
   * @returns void
   * @throws ApiError
   */
  public static startDeploymentCacheCandidate({
    slug,
    deployment,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The zero-traffic deployment candidate to start.
     */
    deployment: string,
    requestBody: StartDeploymentCacheCandidateRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployments/{deployment}/cache-preflight/start',
      path: {
        'slug': slug,
        'deployment': deployment,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
        504: `The wait for a ready candidate expired.`,
      },
    });
  }
  /**
   * See how many serving gateways have staged a prepared promotion.
   * @returns CacheStagingProgress Readiness counts for the prepared attempt.
   * @throws ApiError
   */
  public static getDeploymentCacheStaging({
    slug,
    deployment,
    attemptId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The candidate whose staged responses are being tracked across gateways.
     */
    deployment: string,
    /**
     * The cache_attempt_id of the in-flight promotion.
     */
    attemptId: string,
  }): CancelablePromise<CacheStagingProgress> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployments/{deployment}/cache-preflight/edge-readiness',
      path: {
        'slug': slug,
        'deployment': deployment,
      },
      query: {
        'attempt_id': attemptId,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Prepare the saved edge cache routes for a production candidate.
   * Captures anonymous GET responses from an already-running zero-traffic candidate. Responses become eligible for the shared edge cache only when that deployment takes all production traffic and the saved plan is current.
   * @returns DeploymentCachePreflight Route verdicts and, when preparation succeeded, when the captured responses expire.
   * @throws ApiError
   */
  public static prepareDeploymentCache({
    slug,
    deployment,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The running candidate whose anonymous responses will be captured.
     */
    deployment: string,
    requestBody: StartDeploymentCacheCandidateRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<DeploymentCachePreflight> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployments/{deployment}/cache-preflight/prepare',
      path: {
        'slug': slug,
        'deployment': deployment,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read an automatic cache refresh receipt for this deployment.
   * @returns CacheRefreshReceipt Receipt for the automatic refresh or its undo.
   * @throws ApiError
   */
  public static getDeploymentCacheRefresh({
    slug,
    deployment,
    receiptId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The production deployment associated with this refresh.
     */
    deployment: string,
    /**
     * A specific attempt. When omitted, returns the latest attempt or its undo.
     */
    receiptId?: string,
  }): CancelablePromise<CacheRefreshReceipt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/deployments/{deployment}/cache-refresh',
      path: {
        'slug': slug,
        'deployment': deployment,
      },
      query: {
        'receipt_id': receiptId,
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
   * Retry a failed automatic cache refresh on the same production deployment.
   * Queues the same route group and wake policy while this deployment still serves all production traffic and the saved plan is current. Repeating a request for the same receipt returns its existing retry.
   * @returns CacheRefreshReceipt Receipt for the retry.
   * @throws ApiError
   */
  public static retryDeploymentCacheRefresh({
    slug,
    deployment,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The production deployment associated with this refresh.
     */
    deployment: string,
    requestBody: RetryDeploymentCacheRefreshRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<CacheRefreshReceipt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/deployments/{deployment}/cache-refresh',
      path: {
        'slug': slug,
        'deployment': deployment,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Refresh up to five public GET routes or undo a confirmed cache publish.
   * Queues a bounded anonymous GET for each selected cache rule. The URL
   * rule is always included. Add up to four rules for distinct exact paths
   * on the same hostname. Existing copies retain their normal expiry while
   * Gregale validates all replacements. Each serving gateway applies the
   * group together. The group can wake the app at most once when allow_wake
   * is true.
   * When an expected release ID is supplied, each origin response must
   * include one matching X-Content-Version header before the group applies.
   * Set retain_previous to keep an eligible verified snapshot. To restore
   * it without contacting the origin, send only undo_receipt_id. The
   * restore gets its own receipt and requires gateway confirmation.
   *
   * @returns CacheRefreshReceipt Refresh or undo accepted. Read its receipt to confirm activation.
   * @throws ApiError
   */
  public static createCacheRefresh({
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
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody: CacheRefreshRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<CacheRefreshReceipt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/edge-rules/{id}/cache-refresh',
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
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `A refresh overlaps another publication, or the undo snapshot is unavailable.`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Cache publication is unavailable on the serving gateways.`,
      },
    });
  }
  /**
   * Read a refresh-on-publish receipt.
   * @returns CacheRefreshReceipt Receipt with publication and gateway convergence evidence.
   * @throws ApiError
   */
  public static getCacheRefresh({
    slug,
    id,
    receiptId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * The receipt ID from the POST. When omitted, returns the latest receipt for the rule.
     */
    receiptId?: string,
  }): CancelablePromise<CacheRefreshReceipt> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/edge-rules/{id}/cache-refresh',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'receipt_id': receiptId,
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
        503: `Cache publication status is unavailable.`,
      },
    });
  }
  /**
   * Recheck the cached version of one route from a confirmed publish.
   * Inspects metadata across serving gateways using the receipt's public production hostname and verified version. The check leaves the app parked and the cache untouched.
   * @returns CacheRefreshRecheckResult The receipt's expected version and gateway observations.
   * @throws ApiError
   */
  public static recheckCacheRefresh({
    slug,
    id,
    receiptId,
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
    /**
     * ID of the confirmed receipt containing this route.
     */
    receiptId: string,
    requestBody: CacheRefreshRecheckRequest,
  }): CancelablePromise<CacheRefreshRecheckResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/edge-rules/{id}/cache-refresh/{receipt_id}/recheck',
      path: {
        'slug': slug,
        'id': id,
        'receipt_id': receiptId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The receipt lacks a confirmed, verified publish.`,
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
   * Recheck every route from a confirmed grouped publish.
   * Inspects cache metadata against one serving-gateway roster and returns results or errors for each route. The check leaves the app parked and the cache untouched.
   * @returns CacheRefreshGroupRecheckResult The verified version and current observations for the receipt's routes.
   * @throws ApiError
   */
  public static recheckAllCacheRefreshRoutes({
    slug,
    id,
    receiptId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * ID of the grouped refresh receipt to recheck.
     */
    receiptId: string,
  }): CancelablePromise<CacheRefreshGroupRecheckResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/edge-rules/{id}/cache-refresh/{receipt_id}/recheck-all',
      path: {
        'slug': slug,
        'id': id,
        'receipt_id': receiptId,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        402: `The account plan does not include declarative response caching.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The grouped receipt has no verified version from a confirmed publish.`,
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
   * Save one confirmed publish route as a cache check.
   * Uses the receipt's hostname, route, rule, and verified version. A different saved version requires confirmation of the check ID and version returned by the previous attempt.
   * @returns CacheRefreshSaveCheckResult The saved check or the existing check whose version needs confirmation.
   * @throws ApiError
   */
  public static saveCacheRefreshCheck({
    slug,
    id,
    receiptId,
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
    /**
     * ID of the verified publish used to create the saved check.
     */
    receiptId: string,
    requestBody: CacheRefreshSaveCheckRequest,
  }): CancelablePromise<CacheRefreshSaveCheckResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/edge-rules/{id}/cache-refresh/{receipt_id}/save-check',
      path: {
        'slug': slug,
        'id': id,
        'receipt_id': receiptId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        402: `Saving a published route requires a plan with declarative response caching.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The receipt lacks a confirmed version or the app has reached its saved check limit.`,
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
   * Fetch one edge rule by id.
   * @returns EdgeRuleResponse The edge rule.
   * @throws ApiError
   */
  public static getEdgeRule({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<EdgeRuleResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/edge-rules/{id}',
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
   * Partial-update an edge rule.
   * Every field is optional. `kind` is NOT patchable — rotating
   * kind mid-life would break the action union. To change kind,
   * delete and recreate. `action` replaces the jsonb column
   * whole (no partial-update shape). The app's attack-mode rule
   * (`managed_by: attack_mode`) is refused with 409; change it through
   * `/v1/apps/{slug}/edge-protection/attack-mode`.
   *
   * @returns EdgeRuleResponse Updated rule.
   * @throws ApiError
   */
  public static updateEdgeRule({
    id,
    requestBody,
    ifMatch,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody: UpdateEdgeRuleRequest,
    /**
     * Optional edge-rule set version (the ETag of the app's rule listing). The mutation is refused with 412 when it is no longer the app's latest version.
     */
    ifMatch?: string,
  }): CancelablePromise<EdgeRuleResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/edge-rules/{id}',
      path: {
        'id': id,
      },
      headers: {
        'If-Match': ifMatch,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: edge_rule_conflict — duplicate or overlapping rule state rejected.`,
        412: `If-Match no longer names the app's latest edge-rule set version (edge_rules_version_mismatch). The response ETag carries the current version.`,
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
   * Delete an edge rule.
   * @returns void
   * @throws ApiError
   */
  public static deleteEdgeRule({
    id,
    ifMatch,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * Optional edge-rule set version (the ETag of the app's rule listing). The mutation is refused with 412 when it is no longer the app's latest version.
     */
    ifMatch?: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/edge-rules/{id}',
      path: {
        'id': id,
      },
      headers: {
        'If-Match': ifMatch,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        412: `If-Match no longer names the app's latest edge-rule set version (edge_rules_version_mismatch). The response ETag carries the current version.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Add or remove a kind=waf rule's exclusions.
   * Changes exclude_rule_ids and exclude_fields and keeps the rest of
   * the rule's action and its penalty, so silencing a false positive does
   * not mean restating the whole action. Recorded as a new rule-set
   * version like any PATCH.
   *
   * @returns EdgeRuleResponse The updated rule.
   * @throws ApiError
   */
  public static updateEdgeWafExclusions({
    id,
    requestBody,
    ifMatch,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody: EdgeWAFExclusionsRequest,
    /**
     * Optional edge-rule set version (the ETag of the app's rule listing). The mutation is refused with 412 when it is no longer the app's latest version.
     */
    ifMatch?: string,
  }): CancelablePromise<EdgeRuleResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/edge-rules/{id}/waf-exclusions',
      path: {
        'id': id,
      },
      headers: {
        'If-Match': ifMatch,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `code: edge_rule_conflict — duplicate or overlapping rule state rejected.`,
        412: `If-Match no longer names the app's latest edge-rule set version (edge_rules_version_mismatch). The response ETag carries the current version.`,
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
   * List recorded versions of an app's edge-rule set, newest first.
   * Every committed change to an app's edge rules records the whole rule
   * set as a new version. Up to the 50 newest versions are
   * returned, without rule bodies; the newest 100 are retained.
   *
   * @returns EdgeRuleSetVersionResponse Versions, newest first.
   * @throws ApiError
   */
  public static listEdgeRuleSetVersions({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<Array<EdgeRuleSetVersionResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/edge-rules/versions',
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
   * Fetch one recorded edge-rule set version with its rules.
   * @returns EdgeRuleSetVersionResponse The version and the rules it recorded.
   * @throws ApiError
   */
  public static getEdgeRuleSetVersion({
    slug,
    version,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Rule-set version number, from the versions listing.
     */
    version: number,
  }): CancelablePromise<EdgeRuleSetVersionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/edge-rules/versions/{version}',
      path: {
        'slug': slug,
        'version': version,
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
   * Sampled requests each edge rule matched, newest first.
   * Gateways keep the first 10 matches of each rule per minute
   * as full events (request ID, method, host, path without query string,
   * trusted client IP, country, user agent); hit counts (stats) cover
   * every match. Events are kept 7 days; how far back a plan can read is
   * a plan limit (Free 24 h, Hobby 72 h, Pro and Scale 7 days), and a
   * longer since is clamped (the response reports the effective start).
   *
   * @returns EdgeRuleEventsResponse One page of events.
   * @throws ApiError
   */
  public static listEdgeRuleEvents({
    slug,
    rule,
    outcome,
    requestId,
    since = '24h',
    limit = 50,
    cursor,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Only events for this edge rule id.
     */
    rule?: string,
    /**
     * Only events with this outcome; detected, warned and blocked are kind=waf detections; challenged, rejected, solved and failed are kind=challenge outcomes; boxed is a client put in a penalty box.
     */
    outcome?: 'matched' | 'logged' | 'detected' | 'warned' | 'blocked' | 'challenged' | 'rejected' | 'solved' | 'failed' | 'boxed',
    /**
     * Only events for this request ID, such as the reference a visitor without JavaScript sees on the challenge page.
     */
    requestId?: string,
    /**
     * Duration such as 1h, 24h or 7d.
     */
    since?: string,
    /**
     * Events per page.
     */
    limit?: number,
    /**
     * next_cursor from the previous page.
     */
    cursor?: string,
  }): CancelablePromise<EdgeRuleEventsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/edge-rules/events',
      path: {
        'slug': slug,
      },
      query: {
        'rule': rule,
        'outcome': outcome,
        'request_id': requestId,
        'since': since,
        'limit': limit,
        'cursor': cursor,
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
   * The app's WAF detections grouped for a false-positive review.
   * Reads the app's sampled kind=waf detections
   * (detected, warned and blocked events) and groups
   * them by edge rule, CRS rule and path, with id-like path segments read
   * as {id}. Each group is assessed: likely_false_positive (a documented
   * false positive), likely_attack (most detections from
   * clients flagged on 5 or more paths), excluded (the rule already
   * excludes the CRS rule) or review (including groups flagged from at
   * least 3 clients with none sending most of the detections, which look
   * like a false positive but also like a few addresses probing one
   * endpoint; read the examples). The newest 5,000 detections of each
   * outcome are read and at most 50 groups returned, largest first.
   * Detections are sampled, so counts are lower bounds. The window
   * defaults to 7 days and is clamped to the plan's event window.
   *
   * @returns EdgeWAFReviewResponse The review.
   * @throws ApiError
   */
  public static getEdgeWafReview({
    slug,
    rule,
    since = '7d',
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Only detections of this kind=waf edge rule id, or of this Gregale WAF emergency rule (GM-NNNN).
     */
    rule?: string,
    /**
     * Duration such as 24h or 7d.
     */
    since?: string,
  }): CancelablePromise<EdgeWAFReviewResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/edge-rules/waf-review',
      path: {
        'slug': slug,
      },
      query: {
        'rule': rule,
        'since': since,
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
   * The Gregale WAF emergency rules that check the app's requests.
   * Gregale emergency rules are virtual patches for newly published
   * exploits. They check every app's requests before the app's own edge
   * rules, on every plan. A rule in observe records its matches; a rule in
   * block answers 403. Lists the active rules and the rules this app
   * excludes. A rule's matches appear in the app's edge rule events as
   * "Gregale emergency rule GM-NNNN". Each rule carries its observed and
   * blocked matches on the app's requests over the window, counted by the
   * gateways; `matches` says whether they could be read.
   *
   * @returns EdgeWAFEmergencyAppResponse The active rules and the app's exclusions.
   * @throws ApiError
   */
  public static getEdgeWafEmergency({
    slug,
    window = '24h',
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Window to count matches over.
     */
    window?: '1h' | '24h' | '7d',
  }): CancelablePromise<EdgeWAFEmergencyAppResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/edge-rules/waf-emergency',
      path: {
        'slug': slug,
      },
      query: {
        'window': window,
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
   * Stop one Gregale WAF emergency rule checking the app's requests.
   * Excludes the rule for this app; repeating it changes nothing. The
   * rule must be a current emergency rule. An app excludes at most 50.
   * Gateways apply the change within seconds.
   *
   * @returns EdgeWAFEmergencyAppResponse The app's rules and exclusions after the change.
   * @throws ApiError
   */
  public static excludeEdgeWafEmergencyRule({
    slug,
    rule,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Emergency rule id, GM-0001 to GM-9999.
     */
    rule: string,
  }): CancelablePromise<EdgeWAFEmergencyAppResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/edge-rules/waf-emergency/{rule}/exclusion',
      path: {
        'slug': slug,
        'rule': rule,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `The app already excludes 50 emergency rules (\`edge_waf_emergency_exclusion_limit\`, with \`limit\` and \`observed\`).`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Let an excluded Gregale WAF emergency rule check the app's requests again.
   * Removes the app's exclusion of the rule; removing one the app does not have changes nothing.
   * @returns EdgeWAFEmergencyAppResponse The app's rules and exclusions once the exclusion is removed.
   * @throws ApiError
   */
  public static includeEdgeWafEmergencyRule({
    slug,
    rule,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Emergency rule id, GM-0001 to GM-9999.
     */
    rule: string,
  }): CancelablePromise<EdgeWAFEmergencyAppResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/edge-rules/waf-emergency/{rule}/exclusion',
      path: {
        'slug': slug,
        'rule': rule,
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
   * Per-rule match counts for an app over a window.
   * Gateways count each rule's matches (matched for enforced
   * rules, logged for log-mode rules), at most once per rule per request,
   * and flush them into hourly buckets once a minute; buckets are kept
   * for 14 days. Rules with no matches in the window are omitted.
   *
   * @returns EdgeRuleStatsResponse Per-rule counts.
   * @throws ApiError
   */
  public static getEdgeRuleStats({
    slug,
    window = '24h',
    series = false,
    cacheActivity = false,
    cacheRefreshImpactRuleId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * How far back to total hit counts.
     */
    window?: '1h' | '24h' | '7d',
    /**
     * Also return each rule's hourly totals.
     */
    series?: boolean,
    /**
     * Include observed gateway cache activity by owned cache rule.
     */
    cacheActivity?: boolean,
    /**
     * Compare background and request-triggered wakes for this cache rule around its latest recorded refresh mode switch.
     */
    cacheRefreshImpactRuleId?: string,
  }): CancelablePromise<EdgeRuleStatsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/edge-rules/stats',
      path: {
        'slug': slug,
      },
      query: {
        'window': window,
        'series': series,
        'cache_activity': cacheActivity,
        'cache_refresh_impact_rule_id': cacheRefreshImpactRuleId,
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
   * Protection recipes suggested from an app's own traffic.
   * Reads the app's request telemetry over the last 7 days (or
   * the plan's telemetry retention when shorter) and recommends
   * protection recipes with the parameters to add them with:
   * blocking unverified bots when bots are a noticeable share of
   * requests, rate-limiting busy or failing sign-in paths, and limiting
   * /admin to known IPs. Recipes already added and paths an enabled rule
   * of the same kind covers are skipped. Read-only; apply a suggestion
   * with the recipe (dashboard or `gregale edge-rules recipe`). Plans
   * without request analytics get 402.
   *
   * @returns EdgeRuleRecipeSuggestionsResponse Ranked suggestions, possibly empty.
   * @throws ApiError
   */
  public static getEdgeRuleSuggestions({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<EdgeRuleRecipeSuggestionsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/edge-rules/suggestions',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: feature_not_allowed — request targets a feature the plan does not entitle (async_invoke / queues / delayed_tasks on Free).`,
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
   * Restore an app's edge rules to a recorded version.
   * Replaces every current rule with the version's rules in one
   * transaction, preserving rule IDs, behind fleet convergence. The
   * restore is recorded as a new version. Refused when the version
   * exceeds the current plan's edge-rule quotas or references a deleted
   * CORS preset.
   *
   * @returns EdgeRuleResponse The rules now in force.
   * @throws ApiError
   */
  public static rollbackEdgeRules({
    slug,
    requestBody,
    ifMatch,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: RollbackEdgeRulesRequest,
    /**
     * Optional edge-rule set version (the ETag of the app's rule listing). The mutation is refused with 412 when it is no longer the app's latest version.
     */
    ifMatch?: string,
  }): CancelablePromise<Array<EdgeRuleResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/edge-rules/rollback',
      path: {
        'slug': slug,
      },
      headers: {
        'If-Match': ifMatch,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `The version references a CORS preset that no longer exists.`,
        412: `If-Match no longer names the app's latest edge-rule set version (edge_rules_version_mismatch). The response ETag carries the current version.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Per-route throttle recommender. Read-only: returns a suggested rps/burst per
   * route over the window, clamped to the customer's plan
   * ceiling so the suggestion is always settable.
   *
   * The recommender is ADVICE-ONLY — it never auto-applies.
   * Customers confirm via POST /v1/apps/{slug}/edge-rules.
   *
   * @returns ThrottleSuggestionsResponse Suggestion payload. Source is `prometheus` on success
   * or `degraded: <reason>` on Prometheus failure
   * (response is still 200 with empty Suggestions — the
   * dashboard's empty-state branch handles it).
   *
   * @throws ApiError
   */
  public static getAppThrottleSuggestions({
    slug,
    range = '5m',
  }: {
    /**
     * App slug (lowercase, kebab-case; per-account unique). The recommender walks the per-route rate() for this app's the gateway reader.
     */
    slug: string,
    /**
     * Prometheus window. Closed vocabulary. Defaults to 5m.
     *
     */
    range?: string,
  }): CancelablePromise<ThrottleSuggestionsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/throttle-suggestions',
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
        429: `429 application/problem+json response. Authentication throttling uses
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
