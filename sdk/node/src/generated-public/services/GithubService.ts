/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { GitHubAccountConnections } from '../models/GitHubAccountConnections.js';
import type { GitHubActivityRetryResponse } from '../models/GitHubActivityRetryResponse.js';
import type { GitHubConnectionManageRequest } from '../models/GitHubConnectionManageRequest.js';
import type { GitHubConnectionVerification } from '../models/GitHubConnectionVerification.js';
import type { GitHubDeploymentPolicy } from '../models/GitHubDeploymentPolicy.js';
import type { GitHubDeploymentPolicyPatch } from '../models/GitHubDeploymentPolicyPatch.js';
import type { GitHubInstallationSummary } from '../models/GitHubInstallationSummary.js';
import type { GitHubInstallMutationRequest } from '../models/GitHubInstallMutationRequest.js';
import type { GitHubInstallStatus } from '../models/GitHubInstallStatus.js';
import type { GitHubPushRelease } from '../models/GitHubPushRelease.js';
import type { InstallBindRequest } from '../models/InstallBindRequest.js';
import type { InstallBindResponse } from '../models/InstallBindResponse.js';
import type { RepoResponse } from '../models/RepoResponse.js';
import type { CancelablePromise } from '../../generated/core/CancelablePromise.js';
import { OpenAPI } from '../../generated/core/OpenAPI.js';
import { request as __request } from '../../generated/core/request.js';
export class GithubService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * List this account's GitHub deployment connections.
   * @returns GitHubAccountConnections Deployment installations and a fresh management CSRF token; credentials are never returned.
   * @throws ApiError
   */
  public static listGitHubAccountConnections(): CancelablePromise<GitHubAccountConnections> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/install/connections',
    });
  }
  /**
   * Remove only this account's deployment access and bindings. Preserve login and other accounts.
   * @returns void
   * @throws ApiError
   */
  public static disconnectGitHubAccountConnection({
    installationId,
    requestBody,
  }: {
    /**
     * GitHub installation whose deployment connection should be removed from this account.
     */
    installationId: number,
    requestBody: GitHubConnectionManageRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/install/connections/{installationID}',
      path: {
        'installationID': installationId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `Missing or invalid management CSRF token.`,
      },
    });
  }
  /**
   * Verify live GitHub repository access and installation permissions.
   * @returns GitHubConnectionVerification Current access granted on GitHub.
   * @throws ApiError
   */
  public static verifyGitHubAccountConnection({
    installationId,
    requestBody,
  }: {
    /**
     * Connected GitHub installation whose current access should be verified for this account.
     */
    installationId: number,
    requestBody: GitHubConnectionManageRequest,
  }): CancelablePromise<GitHubConnectionVerification> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/install/connections/{installationID}/verify',
      path: {
        'installationID': installationId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `Verification requires a valid management CSRF token and installation identifier.`,
        404: `Installation not connected to this account.`,
        503: `GitHub verification temporarily unavailable.`,
      },
    });
  }
  /**
   * List repos the user's GitHub App installation can see.
   * Cookie-session-authenticated (NOT API-key). Hydrates the
   * dashboard bind picker's repo dropdown. Returns the repos
   * visible to the user's GitHub App installation — the GitHub integration
   * resolves the per-install token from the session's account.
   *
   * the exact installation must be durably connected to
   * the session's Gregale account before any GitHub call. A separate
   * GitHub sign-in claim is not required. Live installation verification
   * and account-scoped repository access checks still apply.
   *
   * @returns RepoResponse Repos the install can see.
   * @throws ApiError
   */
  public static listInstallableRepos({
    requestBody,
  }: {
    requestBody: InstallBindRequest,
  }): CancelablePromise<Array<RepoResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/install/repos/list',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: invalid_request — missing/malformed body or installation_id.`,
        403: `\`github_install_not_owned\` if the exact installation is not
        connected to the signed-in Gregale account; \`forged\` if the
        live GitHub installation verification fails. Unknown and foreign
        installation IDs have the same response.
        `,
        502: `code: github_unreachable — the GitHub integration could not reach api.github.com; retry in a minute.`,
        503: `code: githubd_not_ready — the GitHub integration is not wired on this host (M7.5 slices 7-8).`,
      },
    });
  }
  /**
   * List repositories visible to the account's GitHub App installation.
   * Bearer API-key surface for customer automation. Requires the
   * dedicated `github:manage` scope. `installation_id` names one of
   * the account's connected installations; without it the account's
   * only installation is used, and an account with several gets a 409
   * `github_installation_required` naming them. Installation
   * credentials are never returned.
   *
   * @returns RepoResponse Repositories currently visible to the account's GitHub App installation.
   * @throws ApiError
   */
  public static listGitHubRepositories({
    installationId,
  }: {
    /**
     * A GitHub App installation connected to the account.
     */
    installationId?: number,
  }): CancelablePromise<Array<RepoResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/github/repos',
      query: {
        'installation_id': installationId,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `The account has not completed GitHub App installation.`,
        409: `The account has several connected installations and none was named.`,
        502: `GitHub could not be reached while listing repositories.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read the GitHub installation and repository binding for an app.
   * Bearer API-key surface for customer automation. Requires the
   * dedicated `github:manage` scope and never returns a CSRF token or
   * installation credentials.
   *
   * @returns GitHubInstallStatus Automation-safe installation and binding snapshot.
   * @throws ApiError
   */
  public static getGitHubConnection({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<GitHubInstallStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/github',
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
   * Remove an app's GitHub repository binding.
   * Bearer API-key surface for customer automation. Requires
   * `github:manage`; the account-level GitHub installation remains
   * available for a later bind. Safe to retry with an idempotency key.
   *
   * @returns GitHubInstallStatus Automation disconnect completed; the installation remains available.
   * @throws ApiError
   */
  public static disconnectGitHubConnection({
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
  }): CancelablePromise<GitHubInstallStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/github',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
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
   * Read the exact production release triggered by a GitHub push.
   * Follow a branch push through its exact deployment and build. A
   * successful HTTP check is the platform's recorded response for that
   * deployment. When one deployment owns 100% of production traffic, the
   * result identifies it separately. For a direct push handled by the default Gregale GitHub
   * Actions workflow, read the workflow attempt and any release it produced.
   * With a configured CI gate, read the upstream CI attempt and its downstream
   * deploy workflow. Repeat with the branch, deployment ID and exact CI and
   * deploy attempts when available. This is a read-only operation.
   *
   * @returns GitHubPushRelease GitHub push and its exact production release when available.
   * @throws ApiError
   */
  public static getGitHubPushRelease({
    slug,
    commitSha,
    branch,
    deploymentId,
    runId,
    runAttempt,
    deployRunId,
    deployRunAttempt,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Full SHA of the pushed commit to look up.
     */
    commitSha: string,
    /**
     * Pushed branch name. Defaults to the app's production branch.
     */
    branch?: string,
    /**
     * Exact deployment from a previous snapshot or an ambiguous match.
     */
    deploymentId?: string,
    /**
     * Exact GitHub run ID. Select the upstream run for CI-gated releases. Supply run_attempt too.
     */
    runId?: string,
    /**
     * Exact attempt of the selected GitHub Actions run.
     */
    runAttempt?: string,
    /**
     * Exact downstream deploy run ID. Supply both upstream selectors and deploy_run_attempt.
     */
    deployRunId?: string,
    /**
     * Exact attempt of the selected downstream deploy run.
     */
    deployRunAttempt?: string,
  }): CancelablePromise<GitHubPushRelease> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/github/pushes/{commit_sha}',
      path: {
        'slug': slug,
        'commit_sha': commitSha,
      },
      query: {
        'branch': branch,
        'deployment_id': deploymentId,
        'run_id': runId,
        'run_attempt': runAttempt,
        'deploy_run_id': deployRunId,
        'deploy_run_attempt': deployRunAttempt,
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
   * Verify the production response from the exact release triggered by a GitHub push.
   * Read the same push and verify the pinned deployment at the canonical public
   * production URL. The check may wake the app. Pending traffic and responses
   * without exact gateway attribution do not count as proof.
   *
   * @returns GitHubPushRelease Exact push status and its production response verification result.
   * @throws ApiError
   */
  public static verifyGitHubPushRelease({
    slug,
    commitSha,
    deploymentId,
    branch,
    deploymentId,
    runId,
    runAttempt,
    deployRunId,
    deployRunAttempt,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Full SHA of the pushed commit to look up.
     */
    commitSha: string,
    /**
     * Exact deployment ID from a previous push read.
     */
    deploymentId: string,
    /**
     * Pushed branch name. Defaults to the app's production branch.
     */
    branch?: string,
    /**
     * Exact deployment from a previous snapshot or an ambiguous match.
     */
    deploymentId?: string,
    /**
     * Exact GitHub run ID. Select the upstream run for CI-gated releases. Supply run_attempt too.
     */
    runId?: string,
    /**
     * Exact attempt of the selected GitHub Actions run.
     */
    runAttempt?: string,
    /**
     * Exact downstream deploy run ID. Supply both upstream selectors and deploy_run_attempt.
     */
    deployRunId?: string,
    /**
     * Exact attempt of the selected downstream deploy run.
     */
    deployRunAttempt?: string,
  }): CancelablePromise<GitHubPushRelease> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/github/pushes/{commit_sha}',
      path: {
        'slug': slug,
        'commit_sha': commitSha,
      },
      query: {
        'branch': branch,
        'deployment_id': deploymentId,
        'run_id': runId,
        'run_attempt': runAttempt,
        'deploy_run_id': deployRunId,
        'deploy_run_attempt': deployRunAttempt,
        'deployment_id': deploymentId,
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
   * Read the customer-owned GitHub deployment policy.
   * Returns the project-level policy applied to source staging,
   * pull-request previews, and preview-to-production internal service
   * calls. A missing policy row resolves to the safe defaults for a new
   * project. Legacy allow_marked compatibility rows are migrated to deny;
   * customers can explicitly opt back in when production calls are safe.
   * An app without a project reports the defaults with an empty
   * `project_id` and its own `production_trigger` and
   * `preview_enabled`.
   *
   * @returns GitHubDeploymentPolicy Current GitHub deployment policy.
   * @throws ApiError
   */
  public static getGitHubDeploymentPolicy({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<GitHubDeploymentPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/github/deployment-policy',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Update the customer-owned GitHub deployment policy.
   * Updates project-level GitHub deployment behaviour. Fields are
   * replace-on-write; omitted fields retain their current values. The
   * ignored_paths list accepts exact paths, one-segment shell globs, and
   * trailing `**` directory patterns. `preview_service_policy=deny`
   * rejects preview calls to production dependencies before discovery or
   * wake-up; `allow_marked` preserves the marked-call compatibility mode.
   * An app without a project can set only `production_trigger` and
   * `preview_enabled`, once it is bound to a repository; other fields
   * answer 409 `project_required`. Mutations require MFA.
   *
   * @returns GitHubDeploymentPolicy Updated GitHub deployment policy.
   * @throws ApiError
   */
  public static patchGitHubDeploymentPolicy({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: GitHubDeploymentPolicyPatch,
  }): CancelablePromise<GitHubDeploymentPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/apps/{slug}/github/deployment-policy',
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
      },
    });
  }
  /**
   * Bind or rebind an app to a visible GitHub repository.
   * Bearer API-key surface for customer automation. Requires
   * `github:manage`. The installation_id must belong to the account and
   * the requested repository must currently be visible to that GitHub App
   * installation. Safe to retry with an idempotency key.
   *
   * @returns InstallBindResponse Automation bind completed and the repository edge is active.
   * @throws ApiError
   */
  public static bindGitHubConnection({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: InstallBindRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<InstallBindResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/github/bind',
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
        403: `Installation ownership or repository-access proof failed.`,
        404: `code: not_found`,
        409: `code: conflict`,
        502: `GitHub could not be reached.`,
        503: `GitHub could not be reached. Sent as 503 by the public edge.`,
      },
    });
  }
  /**
   * Check an app's GitHub repository access now.
   * Bearer API-key surface for customer automation. Requires
   * `github:manage`; GitHub is queried and the app is detached only when
   * its bound repository is no longer accessible.
   *
   * @returns GitHubInstallStatus Post-reconciliation connection projection.
   * @throws ApiError
   */
  public static syncGitHubConnection({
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
  }): CancelablePromise<GitHubInstallStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/github/sync',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        502: `The GitHub repository catalog was unavailable during reconciliation.`,
        503: `The GitHub repository catalog was unavailable during reconciliation. Sent as 503 by the public edge.`,
      },
    });
  }
  /**
   * Retry recent failed GitHub activity for an app.
   * Bearer API-key surface for customer automation. Requires
   * `github:manage`; requeues up to 10 recent dead webhook deliveries
   * and Check Run updates belonging to this account-owned app. The
   * response contains aggregate counts only and never exposes queue
   * identifiers, webhook payloads, or worker errors. Safe to retry with
   * an idempotency key.
   *
   * @returns GitHubActivityRetryResponse Recent failed GitHub activity was queued for recovery.
   * @throws ApiError
   */
  public static retryGitHubActivity({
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
  }): CancelablePromise<GitHubActivityRetryResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/github/activity/retry',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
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
   * Inspect the app's GitHub repository binding.
   * Cookie-session-authenticated (NOT API-key). Returns the durable
   * GitHub installation metadata and the app's repository binding without
   * exposing installation credentials. The response also carries the
   * named CSRF token required by the sync and disconnect actions.
   *
   * @returns GitHubInstallStatus Current installation and binding state.
   * @throws ApiError
   */
  public static getGitHubInstallBinding({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<GitHubInstallStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/install/bind',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        503: `code: capacity — the installation and binding state could not be loaded.`,
      },
    });
  }
  /**
   * Persist the (account, app, installation, repo, branch) bind row.
   * Cookie-session-authenticated (NOT API-key). Persists the
   * GitHub install binding.
   *
   * the exact installation must be durably connected to
   * the session's Gregale account. Requires the named, account-bound
   * bind_app_to_repo CSRF proof. A separate GitHub sign-in claim is not
   * required. Live installation verification and the GitHub integration's current
   * repository access check still run before persistence.
   *
   * On success emits `auth.install.bound` for the audit trail.
   *
   * @returns InstallBindResponse Bind persisted.
   * @throws ApiError
   */
  public static bindAppInstall({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: InstallBindRequest,
  }): CancelablePromise<InstallBindResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/install/bind',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: invalid_request — missing/malformed body, installation_id, or repo_full_name.`,
        403: `Repository binding refused. A valid account-bound
        \`bind_app_to_repo\` CSRF token and named cookie are required.
        \`github_install_not_owned\` if the exact installation is not
        connected to the signed-in Gregale account; \`forged\` if the
        live GitHub installation verification fails. Unknown and foreign
        installation IDs have the same response.
        `,
        404: `code: not_found`,
        502: `code: github_unreachable — the GitHub integration could not reach api.github.com when persisting the bind; retry in a minute.`,
        503: `code: github_unreachable — the GitHub integration could not reach api.github.com when persisting the bind; retry in a minute. Sent as 503 by the public edge.`,
      },
    });
  }
  /**
   * Disconnect an app from its GitHub repository.
   * Cookie-session-authenticated and CSRF-protected. Idempotently removes
   * the app's repository binding and invalidates the GitHub integration's binding cache.
   * The GitHub App installation remains connected to the account so it can
   * be rebound to another repository.
   *
   * @returns GitHubInstallStatus The app is no longer bound to a repository.
   * @throws ApiError
   */
  public static disconnectGitHubApp({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: GitHubInstallMutationRequest,
  }): CancelablePromise<GitHubInstallStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/install/bind',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation — missing or invalid CSRF token for disconnect.`,
        404: `code: not_found`,
        503: `code: capacity — the GitHub integration could not remove the binding.`,
      },
    });
  }
  /**
   * Read the GitHub installation and binding health for an app.
   * Cookie-session-authenticated (NOT API-key). This is the canonical
   * dashboard status endpoint. It returns `not_installed`, `installed`,
   * or `bound` state and never includes sealed installation credentials.
   * A named CSRF token is returned for subsequent sync or disconnect
   * requests.
   *
   * @returns GitHubInstallStatus Current GitHub connection state.
   * @throws ApiError
   */
  public static getGitHubInstallStatus({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<GitHubInstallStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/install',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        503: `code: capacity — the connection state could not be read.`,
      },
    });
  }
  /**
   * Reconcile an app's GitHub repository access immediately.
   * Cookie-session-authenticated and CSRF-protected. Queries GitHub's
   * current installation repository list and detaches the app only when
   * its bound repository is no longer accessible. The response includes
   * the remote repository count and whether this app was detached.
   *
   * @returns GitHubInstallStatus Reconciled connection state.
   * @throws ApiError
   */
  public static syncGitHubInstall({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: GitHubInstallMutationRequest,
  }): CancelablePromise<GitHubInstallStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/install/sync',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation — a valid CSRF token is required for GitHub sync.`,
        409: `code: github_not_bound or github_install_not_found — the app or installation must be connected first.`,
        502: `code: github_unreachable — GitHub could not be queried.`,
        503: `code: capacity — the connection state could not be reconciled.`,
      },
    });
  }
  /**
   * Retry failed GitHub activity from the signed-in dashboard session.
   * This cookie-session action is CSRF-protected and requeues up to 10
   * recent dead webhook deliveries and Check Run updates belonging to
   * the signed-in account's app. It returns aggregate counts only;
   * queue identifiers, webhook payloads, and worker errors remain private.
   *
   * @returns GitHubActivityRetryResponse Browser recovery request accepted; aggregate retry counts are returned.
   * @throws ApiError
   */
  public static retryGitHubInstallActivity({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: GitHubInstallMutationRequest,
  }): CancelablePromise<GitHubActivityRetryResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/install/activity/retry',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation — a valid CSRF token is required for GitHub activity retry.`,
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
   * List the GitHub installations a company organization owns.
   * Company projects link repositories only through these installations. An owner or admin connects one from Connect GitHub with the organization selected. Members' personal installations are not listed; tokens are never returned.
   * @returns GitHubInstallationSummary The organization's installations; empty before one is connected or before billing adoption.
   * @throws ApiError
   */
  public static listOrgGitHubInstallations({
    organization,
  }: {
    /**
     * Company organization slug that owns the addressed project; requires current membership and compatible organization credentials.
     */
    organization: string,
  }): CancelablePromise<Array<GitHubInstallationSummary>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{organization}/github/installations',
      path: {
        'organization': organization,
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
}
