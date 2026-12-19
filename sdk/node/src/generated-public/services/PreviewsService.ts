/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AppResponse } from '../models/AppResponse.js';
import type { CreatePreviewRequest } from '../models/CreatePreviewRequest.js';
import type { DeploymentResponse } from '../models/DeploymentResponse.js';
import type { FirstGitPreview } from '../models/FirstGitPreview.js';
import type { FirstGitPreviewList } from '../models/FirstGitPreviewList.js';
import type { FirstGitPreviewOperation } from '../models/FirstGitPreviewOperation.js';
import type { FirstGitPreviewPlanRequest } from '../models/FirstGitPreviewPlanRequest.js';
import type { FirstGitProductionTracking } from '../models/FirstGitProductionTracking.js';
import type { FirstGitTrackingRequest } from '../models/FirstGitTrackingRequest.js';
import type { PreviewBrowserCheck } from '../models/PreviewBrowserCheck.js';
import type { PreviewBrowserFixComparison } from '../models/PreviewBrowserFixComparison.js';
import type { PreviewBrowserRetry } from '../models/PreviewBrowserRetry.js';
import type { PreviewBrowserRetryRequest } from '../models/PreviewBrowserRetryRequest.js';
import type { PreviewConfigurationRetryRequest } from '../models/PreviewConfigurationRetryRequest.js';
import type { PreviewConfigurationRetryResponse } from '../models/PreviewConfigurationRetryResponse.js';
import type { PreviewEnvironmentStatusResponse } from '../models/PreviewEnvironmentStatusResponse.js';
import type { PreviewFixTrackingOptions } from '../models/PreviewFixTrackingOptions.js';
import type { PreviewFixTrackingResponse } from '../models/PreviewFixTrackingResponse.js';
import type { PreviewInspection } from '../models/PreviewInspection.js';
import type { PreviewInspectionResult } from '../models/PreviewInspectionResult.js';
import type { PreviewProductionHandoff } from '../models/PreviewProductionHandoff.js';
import type { PreviewRequest } from '../models/PreviewRequest.js';
import type { PreviewRequestEvidence } from '../models/PreviewRequestEvidence.js';
import type { PreviewRequestResult } from '../models/PreviewRequestResult.js';
import type { PreviewResourceResponse } from '../models/PreviewResourceResponse.js';
import type { PreviewRouteComparison } from '../models/PreviewRouteComparison.js';
import type { PreviewRouteVerification } from '../models/PreviewRouteVerification.js';
import type { PreviewURLInspection } from '../models/PreviewURLInspection.js';
import type { PreviewURLInspectionResult } from '../models/PreviewURLInspectionResult.js';
import type { PreviewVerificationRequest } from '../models/PreviewVerificationRequest.js';
import type { PreviewVerificationResponse } from '../models/PreviewVerificationResponse.js';
import type { StagedPreviewRouteRequest } from '../models/StagedPreviewRouteRequest.js';
import type { CancelablePromise } from '../../generated/core/CancelablePromise.js';
import { OpenAPI } from '../../generated/core/OpenAPI.js';
import { request as __request } from '../../generated/core/request.js';
export class PreviewsService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * Find recent private Git previews to resume from another client.
   * Requires personal workspace deploy access. Returns up to 20 recent reviews with any accepted deployment identity. Refresh the selected review before applying. This read never starts a build or wakes a preview.
   * @returns FirstGitPreviewList Retained preview reviews, newest first.
   * @throws ApiError
   */
  public static listFirstGitPreviews(): CancelablePromise<FirstGitPreviewList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/first-git-previews',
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
   * Review a private first preview from a GitHub repository or pull request URL.
   * Requires account-wide deploy access. Resolves the exact head through the connected installation, reports quota for a repository preview, and inspects one FastAPI workload without allocating an app or build.
   * @returns FirstGitPreview Reviewed first Git preview source and configuration requirements.
   * @throws ApiError
   */
  public static planFirstGitPreview({
    requestBody,
  }: {
    requestBody: FirstGitPreviewPlanRequest,
  }): CancelablePromise<FirstGitPreview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/first-git-previews/plan',
      body: requestBody,
      mediaType: 'application/json',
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
   * Apply the reviewed preview, production stage, or first activation.
   * Requires account-wide deploy access and a current signed review for this account. When a preview key is missing, secret request access lets the caller obtain a signed-in owner entry link. Apply the same operation again after the owner sets the test value. Set stage_production to stage a verified repository preview's commit in the default production scope with zero traffic. Set activate_production with the signed activation_review to publish the exact staged production release after approval. Retries recover the exact accepted deployment or activation.
   * @returns FirstGitPreview Configuration is required or the review has changed, or the production activation receipt is available. Missing keys include the signed-in owner entry link.
   * @returns DeploymentResponse The exact deployment was accepted.
   * @throws ApiError
   */
  public static applyFirstGitPreview({
    requestBody,
  }: {
    requestBody: FirstGitPreviewOperation,
  }): CancelablePromise<FirstGitPreview | DeploymentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/first-git-previews/apply',
      body: requestBody,
      mediaType: 'application/json',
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
   * Review configuration or recover the accepted first Git deployment.
   * Requires account-wide deploy access and the operation ID. Reports missing keys in the requested scope before acceptance and the retained deployment identity afterward. Set activate_production to review or read the activation receipt without probing.
   * @returns FirstGitPreview Resumable first Git preview operation and its accepted deployment, when available.
   * @throws ApiError
   */
  public static getFirstGitPreviewStatus({
    requestBody,
  }: {
    requestBody: FirstGitPreviewOperation,
  }): CancelablePromise<FirstGitPreview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/first-git-previews/status',
      body: requestBody,
      mediaType: 'application/json',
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
   * Verify the response of the exact first Git deployment.
   * Requires account-wide deploy access and the operation ID. Runs the reviewed GET against the accepted deployment once it is ready. With stage_production, the result contains the saved production response metadata. With activate_production, returns the activation review or checks the public response against the exact activated deployment. The application request may wake the app.
   * @returns FirstGitPreview Exact preview or production response evidence from the approved check.
   * @throws ApiError
   */
  public static verifyFirstGitPreview({
    requestBody,
  }: {
    requestBody: FirstGitPreviewOperation,
  }): CancelablePromise<FirstGitPreview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/first-git-previews/verify',
      body: requestBody,
      mediaType: 'application/json',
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
   * Review or follow the production branch after verified first activation.
   * Requires account-wide deploy and GitHub management access. Request with the original operation ID to review the repository and branch tip. Submit the review token after explicit approval to enable future production pushes. Supply a commit SHA to see the deployment initiated by that push and check its exact response on the canonical production hostname.
   * @returns FirstGitProductionTracking The production tracking review, durable binding receipt, or push and public response evidence.
   * @throws ApiError
   */
  public static firstGitProductionTracking({
    requestBody,
  }: {
    requestBody: FirstGitTrackingRequest,
  }): CancelablePromise<FirstGitProductionTracking> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/first-git-previews/production-tracking',
      body: requestBody,
      mediaType: 'application/json',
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
   * Enable automatic private previews after verifying the reviewed release.
   * Requires account-wide deploy access and explicit approval. Records the verified exact release and enables private builds on subsequent pushes to this pull request. With repository_scope, approves future same-repository pull requests targeting the reviewed base branch. The application check may wake the app.
   * @returns FirstGitPreview Saved approval for future private GitHub pull request previews.
   * @throws ApiError
   */
  public static enableFirstGitPreviewAutomation({
    requestBody,
  }: {
    requestBody: FirstGitPreviewOperation,
  }): CancelablePromise<FirstGitPreview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/first-git-previews/enable-previews',
      body: requestBody,
      mediaType: 'application/json',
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
   * Get a first-class preview resource.
   * Returns preview identity, public URL, expiration, latest preview and
   * production deployments, safe changes from production, and links to
   * the native streaming logs, time-windowed metrics, and configuration
   * endpoints. Secret values and ciphertext are never included.
   *
   * @returns PreviewResourceResponse Preview resource and production comparison.
   * @throws ApiError
   */
  public static getPreview({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<PreviewResourceResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/preview/{slug}',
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
   * Track the first preview deployment of an exact fix commit.
   * Requires deploy access to the parent app. Repeating the request returns the existing selection. With explicit publication approval, Gregale queues an update to the existing GitHub preview check after the selected release verifies and while it remains current.
   * @returns PreviewFixTrackingResponse Durable selection for the exact failed deployment and fix commit.
   * @throws ApiError
   */
  public static trackPreviewFix({
    slug,
    preview,
    id,
    commit,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Root preview app slug for the parent app named by slug.
     */
    preview: string,
    /**
     * Exact failed preview deployment ID.
     */
    id: string,
    /**
     * Full SHA of the pushed fix.
     */
    commit: string,
    requestBody?: PreviewFixTrackingOptions,
  }): CancelablePromise<PreviewFixTrackingResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/preview-fix-tracks/{preview}/{id}/{commit}',
      path: {
        'slug': slug,
        'preview': preview,
        'id': id,
        'commit': commit,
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
   * Read a tracked fix, its pinned deployment, and any approved GitHub publication.
   * @returns PreviewFixTrackingResponse Pending or pinned preview fix selection.
   * @throws ApiError
   */
  public static getTrackedPreviewFix({
    slug,
    preview,
    id,
    commit,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Root preview app slug for the parent app named by slug.
     */
    preview: string,
    /**
     * Exact failed preview deployment ID.
     */
    id: string,
    /**
     * Full SHA of the pushed fix.
     */
    commit: string,
  }): CancelablePromise<PreviewFixTrackingResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/preview-fix-tracks/{preview}/{id}/{commit}',
      path: {
        'slug': slug,
        'preview': preview,
        'id': id,
        'commit': commit,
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
   * Read the current-head workload set for a GitHub PR preview.
   * By default the slug identifies the root of a recorded GitHub PR preview.
   * The response evaluates only preview deployments for the recorded
   * commit. It never reports a root as ready while an expected sibling is
   * missing, building, failed, or on an older commit. Closed PRs are not
   * ready. Developer previews and unrecorded legacy PR previews return 404.
   * Requires a deployment-read grant for the named preview.
   * The diagnosis reports the failed stage, exact deployment logs, and
   * stored application verification for the current head when available.
   *
   * @returns PreviewEnvironmentStatusResponse Current-head preview environment status.
   * @throws ApiError
   */
  public static getPreviewEnvironmentStatus({
    slug,
    workload = false,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Allow a non-root preview slug. For a non-root workload, the response includes only the authorized workload in members, leaves root_slug empty, and reports the PR head and aggregate readiness.
     */
    workload?: boolean,
  }): CancelablePromise<PreviewEnvironmentStatusResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/preview/{slug}/environment',
      path: {
        'slug': slug,
      },
      query: {
        'workload': workload,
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
   * Follow a recorded PR preview to its staged production deployment.
   * Requires read access to the production app. Returns the confirmed merge, preview evidence, and exact staged production release. Recorded single-app merges remain readable after preview teardown.
   * @returns PreviewProductionHandoff Production handoff, including the exact candidate and release evidence when available.
   * @throws ApiError
   */
  public static getPreviewProduction({
    slug,
    repository,
    verificationPath,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * GitHub owner/repository from the pull request URL. Narrows the lookup when app and PR number alone are ambiguous.
     */
    repository?: string,
    /**
     * Check whether the retained preview verification ran a passing GET on this path.
     */
    verificationPath?: string,
  }): CancelablePromise<PreviewProductionHandoff> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/preview/{slug}/production',
      path: {
        'slug': slug,
      },
      query: {
        'repository': repository,
        'verification_path': verificationPath,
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
   * Read an exact browser check for a recorded PR preview.
   * @returns PreviewBrowserCheck Retained browser outcome and selected workload deployments.
   * @throws ApiError
   */
  public static getPreviewBrowserCheck({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * ID of the retained preview browser check.
     */
    id: string,
  }): CancelablePromise<PreviewBrowserCheck> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/preview/{slug}/browser-checks/{id}',
      path: {
        'slug': slug,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Compare a failed required browser check with a fix run.
   * Select the first later run for a fix commit or reopen an exact run.
   * Returns a pending result while waiting and pins both checks and their
   * workload deployments once a candidate is available.
   *
   * @returns PreviewBrowserFixComparison Stored browser fix comparison.
   * @throws ApiError
   */
  public static comparePreviewBrowserFix({
    slug,
    id,
    fixCommitSha,
    fixBrowserCheckId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * ID of the failed browser check to use as the baseline.
     */
    id: string,
    /**
     * Full commit SHA of the proposed preview fix.
     */
    fixCommitSha?: string,
    /**
     * ID of the browser run that tested the proposed fix.
     */
    fixBrowserCheckId?: string,
  }): CancelablePromise<PreviewBrowserFixComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/preview/{slug}/browser-checks/{id}/compare',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'fix_commit_sha': fixCommitSha,
        'fix_browser_check_id': fixBrowserCheckId,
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
   * Verify the application response of an exact PR preview deployment.
   * Sends one owner-authorized GET to the ready root deployment of the
   * requested PR head. Records HTTP status and deployment identity for the
   * GitHub check. A head or deployment change returns 409. The response
   * contains no application body. Supports the PR-bound preview-verify
   * GitHub OIDC capability and account deploy access.
   *
   * @returns PreviewVerificationResponse Application response evidence. Only HTTP 2xx verifies.
   * @throws ApiError
   */
  public static verifyPreview({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: PreviewVerificationRequest,
  }): CancelablePromise<PreviewVerificationResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/preview/{slug}/verify',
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
   * Read the verified GET route on one exact PR preview deployment.
   * Requires deploy access and a serving single-app pull request preview.
   * Returns bounded application text and the release identity. A deployment
   * that stops serving returns 409.
   *
   * @returns PreviewRequestResult Response evidence from the selected deployment.
   * @throws ApiError
   */
  public static requestPreview({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: PreviewRequest,
  }): CancelablePromise<PreviewRequestResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/preview/{slug}/request',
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
   * Review the current failed or cancelled GitHub browser job.
   * @returns PreviewBrowserRetry Reviewed browser retry or retained receipt.
   * @throws ApiError
   */
  public static planPreviewBrowserRetry({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: PreviewBrowserRetryRequest,
  }): CancelablePromise<PreviewBrowserRetry> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/preview/{slug}/browser-retries',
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
   * Read a browser retry receipt and its observed GitHub attempt.
   * @returns PreviewBrowserRetry The browser retry review or its recorded outcome if already applied.
   * @throws ApiError
   */
  public static getPreviewBrowserRetry({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * ID of the saved preview browser retry.
     */
    id: string,
  }): CancelablePromise<PreviewBrowserRetry> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/preview/{slug}/browser-retries/{id}',
      path: {
        'slug': slug,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Rerun the exact browser job in a current reviewed plan.
   * @returns PreviewBrowserRetry The accepted retry of the selected preview browser job.
   * @throws ApiError
   */
  public static applyPreviewBrowserRetry({
    slug,
    id,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * ID of the reviewed browser retry to apply.
     */
    id: string,
    requestBody: PreviewBrowserRetryRequest,
  }): CancelablePromise<PreviewBrowserRetry> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/preview/{slug}/browser-retries/{id}/apply',
      path: {
        'slug': slug,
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
   * Retry an exact PR preview head after repairing its configuration.
   * Requests a retry for a recorded single-app GitHub preview without a build.
   * Requires deploy access. A closed, changed, or already-deployed head
   * returns 409. Concurrent requests for the same head share one retry.
   *
   * @returns PreviewConfigurationRetryResponse Retry requested for the recorded PR head.
   * @throws ApiError
   */
  public static retryPreviewConfiguration({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: PreviewConfigurationRetryRequest,
  }): CancelablePromise<PreviewConfigurationRetryResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/preview/{slug}/configuration/retry',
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
   * Tear down a preview app.
   * One-click destroy of a preview app row. Typically fired from a "Tear down this preview" link
   * posted to the GitHub pull request by the GitHub integration. Distinct from
   * `DELETE /v1/apps/{slug}` because the preview teardown also
   * stamps `apps.preview_pr_state='torn_down'` so the janitor
   * doesn't re-process the row on a subsequent tick, and emits a
   * distinct audit kind (`preview.destroyed_by_customer` vs
   * `app.deleted`).
   *
   * @returns void
   * @throws ApiError
   */
  public static destroyPreview({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/preview/{slug}/destroy',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `404 — slug does not identify a preview app. Use DELETE /v1/apps/{slug} to destroy a production app.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Inspect a protected PR preview deployment with GET or HEAD.
   * Requires deploy access or an app-agent previews:request grant for the
   * production parent app. Supply a PR number or an exact deployment UUID.
   * The optional workload selects a member of the recorded PR preview.
   * Requests for a sibling workload also require access to its production
   * app. A PR number selects the workload's deployment from one ready
   * preview snapshot. A selected deployment that stops serving returns
   * 409. The request can wake the preview and execute application code.
   * Set trace to receive a request ID and, on debugger-enabled plans, a
   * retained evidence lookup.
   *
   * @returns PreviewInspectionResult Exact release identity and bounded application response evidence.
   * @throws ApiError
   */
  public static inspectPreview({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: PreviewInspection,
  }): CancelablePromise<PreviewInspectionResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/preview-request',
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
   * Inspect a protected PR preview from a Gregale URL.
   * Resolves a platform-managed PR preview URL or deployment-specific
   * preview URL through the deployment registry. Supply path with an exact
   * Gregale dashboard preview deployment link to test that release. Uses
   * the caller's preview access and pins the release before sending GET or HEAD.
   * Returns the release evidence and arguments to repeat the exact request.
   * Set trace to capture diagnostics for the selected release.
   *
   * @returns PreviewURLInspectionResult Exact release evidence and replay arguments.
   * @throws ApiError
   */
  public static inspectPreviewUrl({
    requestBody,
  }: {
    requestBody: PreviewURLInspection,
  }): CancelablePromise<PreviewURLInspectionResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/previews/request',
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
   * Read an exact retained preview request from a signed-in evidence link or managed preview URL.
   * A signed-in dashboard evidence link identifies the original request
   * and its deployment. Alternatively pass a managed preview URL and its
   * public request ID. An exact preview hostname must name the original
   * release. Requires log access for the preview's production parent and
   * workload, and a debugger-enabled plan.
   *
   * @returns PreviewRequestEvidence Exact preview request evidence.
   * @throws ApiError
   */
  public static getPreviewRequestEvidenceByUrl({
    url,
    requestId,
    allowedAppId,
  }: {
    /**
     * Signed-in link identifying the retained preview request.
     */
    url: string,
    /**
     * Required with a managed preview URL. Omit when url is a signed-in evidence link.
     */
    requestId?: string,
    /**
     * Optional repeated production app UUIDs that narrow diagnostic consent.
     */
    allowedAppId?: Array<string>,
  }): CancelablePromise<PreviewRequestEvidence> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/previews/request-evidence',
      query: {
        'url': url,
        'request_id': requestId,
        'allowed_app_id': allowedAppId,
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
   * Read an exact saved preview request comparison.
   * Reads two retained observations without sending an application request.
   * @returns PreviewRouteComparison The original and later requests.
   * @throws ApiError
   */
  public static getPreviewRouteComparison({
    url,
    allowedAppId,
  }: {
    /**
     * Signed-in link identifying the saved preview route comparison.
     */
    url: string,
    /**
     * Optional repeated production app UUIDs narrowing diagnostic consent.
     */
    allowedAppId?: Array<string>,
  }): CancelablePromise<PreviewRouteComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/previews/request-comparison',
      query: {
        'url': url,
        'allowed_app_id': allowedAppId,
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
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Run the same captured GET on an exact later preview release.
   * Requires diagnostic and deploy access. Confirms the original path,
   * pull request and workload before sending one traced request to the
   * selected serving deployment. The comparison links expose no path.
   *
   * @returns PreviewRouteComparison The original and later requests and their signed-in comparison link.
   * @throws ApiError
   */
  public static verifyPreviewRoute({
    requestBody,
  }: {
    requestBody: PreviewRouteVerification,
  }): CancelablePromise<PreviewRouteComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/previews/request-comparison',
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
        502: `The selected preview could not return a trusted response.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Check the original GET on the exact staged production deployment.
   * Requires diagnostic and deploy access. Confirms the same route and the
   * original deployment for GitHub's recorded merge SHA. The GET runs at
   * zero production traffic. An unsuccessful check holds promotion.
   *
   * @returns PreviewRouteComparison The saved comparison and retained staged route outcome.
   * @throws ApiError
   */
  public static checkStagedPreviewRoute({
    requestBody,
  }: {
    requestBody: StagedPreviewRouteRequest,
  }): CancelablePromise<PreviewRouteComparison> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/previews/request-comparison/staged',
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
   * Read retained evidence for an exact protected preview request.
   * Use the trace lookup from preview inspection. Requires access to
   * application logs for the production parent and selected workload,
   * and a plan with the debugger. Reads retained platform metadata and
   * bounded trace-correlated runtime logs for the original deployment.
   *
   * @returns PreviewRequestEvidence The retained request diagnostics for the selected app workload and deployment.
   * @throws ApiError
   */
  public static getPreviewRequestEvidence({
    slug,
    requestId,
    deploymentId,
    workloadApp,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Gateway request ID recorded for this preview deployment.
     */
    requestId: string,
    /**
     * The exact preview deployment that handled the request.
     */
    deploymentId: string,
    /**
     * Parent app slug of the workload that handled the request.
     */
    workloadApp: string,
  }): CancelablePromise<PreviewRequestEvidence> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/debug/preview-requests/{request_id}',
      path: {
        'slug': slug,
        'request_id': requestId,
      },
      query: {
        'deployment_id': deploymentId,
        'workload_app': workloadApp,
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
   * Provision or reopen a pull-request preview app.
   * Creates the stable `pr-{N}-{parent_slug}` preview environment for a
   * production app. The operation is idempotent for the same pull request
   * and returns the app metadata; deploy source separately with
   * `POST /v1/apps/{slug}/deployments/source-ref`.
   *
   * @returns AppResponse Existing preview environment returned.
   * @throws ApiError
   */
  public static createPreview({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreatePreviewRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<AppResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/previews',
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
      },
    });
  }
}
