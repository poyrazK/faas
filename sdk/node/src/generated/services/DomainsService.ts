/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CreateCustomDomainRequest } from '../models/CreateCustomDomainRequest.js';
import type { CustomDomainHostsResponse } from '../models/CustomDomainHostsResponse.js';
import type { CustomDomainResponse } from '../models/CustomDomainResponse.js';
import type { DomainApplyRequest } from '../models/DomainApplyRequest.js';
import type { DomainApplyResponse } from '../models/DomainApplyResponse.js';
import type { DomainDoctorReport } from '../models/DomainDoctorReport.js';
import type { DomainManifest } from '../models/DomainManifest.js';
import type { DomainPlan } from '../models/DomainPlan.js';
import type { Problem } from '../models/Problem.js';
import type { ResourceStatus } from '../models/ResourceStatus.js';
import type { SetCustomDomainHostsRequest } from '../models/SetCustomDomainHostsRequest.js';
import type { CancelablePromise } from '../core/CancelablePromise.js';
import { OpenAPI } from '../core/OpenAPI.js';
import { request as __request } from '../core/request.js';
export class DomainsService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * List custom domain bindings.
   * @returns CustomDomainResponse Custom-domain bindings on the account.
   * @throws ApiError
   */
  public static listDomains(): CancelablePromise<Array<CustomDomainResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/domains',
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
   * Bind a custom domain.
   * @returns CustomDomainResponse The new custom-domain binding.
   * @throws ApiError
   */
  public static createDomain({
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Domain-bind payload — domain string + target app slug. See CreateCustomDomainRequest.
     */
    requestBody: CreateCustomDomainRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<CustomDomainResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/domains',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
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
   * Review a declarative set of domain bindings.
   * Reads one consistent snapshot without DNS probes or writes. Lists creates,
   * moves and unchanged bindings, serving destination deployments, and default
   * selections that a move clears. Omitted domains remain attached. All apps
   * must share an account namespace and organization and the caller needs
   * deployment-write access to every source and destination. A move requires
   * verified ownership and a serving destination; it does not smoke-test the
   * application. Traffic publication is validated again during atomic apply.
   *
   * @returns DomainPlan Proposed binding changes and their private-identity-bound fingerprint.
   * @throws ApiError
   */
  public static planDomains({
    requestBody,
  }: {
    requestBody: DomainManifest,
  }): CancelablePromise<DomainPlan> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/domains/plan',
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
   * Atomically apply reviewed domain bindings.
   * Reauthorizes every binding, captures its current claim and serving
   * deployment set under routing and billing-subject locks, and requires the
   * exact reviewed fingerprint. A stale plan returns 409 without changes.
   * Moves retain TXT proof, verification, certificate state, wildcard host
   * allowlists and issuance budgets; source default-domain selections are
   * cleared. New claims follow normal DNS verification and pending quotas.
   * No provider DNS, deployment traffic, or application policy is changed.
   * Use the returned rollback manifest to review a move back. Rollback does
   * not detach new claims or restore default selections. Reuse the plan
   * fingerprint as Idempotency-Key for request-bound response replay.
   *
   * @returns DomainApplyResponse Committed bindings, the reviewed plan and previous binding manifest.
   * @throws ApiError
   */
  public static applyDomains({
    requestBody,
    idempotencyKey,
  }: {
    requestBody: DomainApplyRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<DomainApplyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/domains/apply',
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
   * Show a custom domain's cert details.
   * Returns the durable domain row + the live cert chain
   * (NotAfter, SANs) by dialing port-443 and reading the leaf
   * cert. Used by `gregale domains show <domain>`.
   *
   * @returns CustomDomainResponse The domain row + cert details.
   * @throws ApiError
   */
  public static getDomain({
    domain,
  }: {
    /**
     * The custom domain string (e.g. `app.example.com`).
     */
    domain: string,
  }): CancelablePromise<CustomDomainResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/domains/{domain}',
      path: {
        'domain': domain,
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
   * Remove a custom domain binding.
   * @returns void
   * @throws ApiError
   */
  public static deleteDomain({
    domain,
  }: {
    /**
     * The custom domain string (e.g. `app.example.com`).
     */
    domain: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/domains/{domain}',
      path: {
        'domain': domain,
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
   * Read a custom domain's conditions.
   * Preview (resource-conditions capability). The domain's Ready,
   * Verified and CertificateReady conditions, from the domain's recorded
   * verification and certificate state and never stored. Unlike
   * GET /v1/domains/{domain} it never connects to the domain, so it is
   * safe to poll. None of its conditions is terminal: DNS can change
   * outside Gregale. Cache-Control no-store.
   *
   * @returns ResourceStatus The custom domain's conditions.
   * @returns Problem Missing sign-in, read scope or MFA, a domain this account does not own, the capability turned off, or the rate limit.
   * @throws ApiError
   */
  public static getDomainStatus({
    domain,
  }: {
    /**
     * The custom domain whose conditions are read.
     */
    domain: string,
  }): CancelablePromise<ResourceStatus | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/domains/{domain}/status',
      path: {
        'domain': domain,
      },
    });
  }
  /**
   * Re-verify a domain's DNS + cert.
   * Runs a bounded ownership TXT check and routing/TLS probes using the
   * background verifier's claim-bound logic. Concurrent checks for the same
   * claim are coalesced; a durable 15-second cooldown limits repeated probes
   * across API processes. Returns CustomDomainResponse with independent
   * readiness states, DNS diagnostics, and retry scheduling. DNS or TLS that
   * is not ready is a successful check with a non-ready response, not a
   * transport failure. Expired claims require recreation. The same
   * Idempotency-Key replays its original response; use a new key to recheck.
   *
   * @returns CustomDomainResponse Current ownership, routing and TLS readiness with fresh diagnostic checks. Retry-After indicates the minimum manual-check interval.
   * @throws ApiError
   */
  public static verifyDomain({
    domain,
    idempotencyKey,
  }: {
    /**
     * The custom domain to re-verify (e.g. `app.example.com`). The same shape as the GET path; verify walks DNS + cert while show returns the durable row.
     */
    domain: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<CustomDomainResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/domains/{domain}/verify',
      path: {
        'domain': domain,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        422: `Older servers report domain_verification_failed or
        domain_cert_not_issued for TLS probe failures. Current servers
        return a non-ready CustomDomainResponse with HTTP 200 for DNS
        and certificate configuration problems.
        `,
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
   * Set a verified custom domain as the app default.
   * Atomically replaces the app's previous default custom domain.
   * The domain must be verified and belong to the authenticated account.
   * Used by `gregale domains set-default <domain>`.
   *
   * @returns CustomDomainResponse The selected domain binding with `default=true`.
   * @throws ApiError
   */
  public static setDefaultDomain({
    domain,
    idempotencyKey,
  }: {
    /**
     * The verified custom domain to make the app's canonical host.
     */
    domain: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<CustomDomainResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/domains/{domain}/default',
      path: {
        'domain': domain,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `The domain is unverified, routes to another app, or belongs to a suspended tenant and cannot be selected.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Re-arm an expired or backed-off TXT verification challenge.
   * @returns any Verification was queued for the next bounded poller cycle.
   * @throws ApiError
   */
  public static retryDomainVerification({
    domain,
    idempotencyKey,
  }: {
    /**
     * Customer-owned custom domain to re-arm for TXT verification.
     */
    domain: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<any> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/domains/{domain}/retry',
      path: {
        'domain': domain,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `The domain is already verified.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Run the 5-check domain doctor.
   * Returns the per-domain doctor report. The five checks map
   * 1:1 to the Render-style custom-domain check: dns_record,
   * points_to_gregale, tls_certificate, caa_permits,
   * ipv6_conflict. Each check carries a Status (ok / fail /
   * pending / na), Detail, Observed, Remediation, and a
   * per-probe CheckedAt. Used by `gregale domains doctor
   * <domain>`.
   *
   * The handler reads the latest observation row from
   * `domain_doctor_observations` (the dns_poller writes a
   * row every 30s). When the row is older than
   * FAAS_DOMAIN_DOCTOR_TTL_SECONDS (default 300) or missing,
   * the handler triggers a synchronous re-probe with a 5s
   * budget. Stale=true is the visible degradation; the
   * response is still 200 with the per-check Status.
   *
   * 503 CodeDoctorDisabled is returned when the operator
   * hasn't set FAAS_DOMAIN_DOCTOR_ENABLED. The route stays
   * registered so the CLI gets a deterministic error code
   * (matches the pre-#911 pattern in `api/flags.go`).
   *
   * @returns DomainDoctorReport The doctor report. `stale:true` means the cached row was older than the TTL when the handler ran a synchronous re-probe.
   * @throws ApiError
   */
  public static getDomainDoctor({
    domain,
  }: {
    /**
     * The custom domain to diagnose (e.g. `app.example.com`).
     */
    domain: string,
  }): CancelablePromise<DomainDoctorReport> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/domains/{domain}/doctor',
      path: {
        'domain': domain,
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
        503: `Doctor is dark-launched (CodeDoctorDisabled) or the probe pass failed (CodeDoctorUnavailable).`,
      },
    });
  }
  /**
   * Read a wildcard domain's host allowlist.
   * Returns the names below the wildcard that may hold an on-demand
   * certificate. `restricted: false` means no
   * allowlist is set and every name below the wildcard may.
   *
   * @returns CustomDomainHostsResponse The host allowlist.
   * @throws ApiError
   */
  public static getDomainHosts({
    domain,
  }: {
    /**
     * The wildcard custom domain (e.g. `*.example.com`).
     */
    domain: string,
  }): CancelablePromise<CustomDomainHostsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/domains/{domain}/hosts',
      path: {
        'domain': domain,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        422: `Only a wildcard custom domain has a host allowlist to read.`,
      },
    });
  }
  /**
   * Replace a wildcard domain's host allowlist.
   * Only the listed names below the wildcard get certificates; the edge
   * refuses every other server name, so random names cannot spend the
   * wildcard's new-host budget. Names are the part of the host before
   * the wildcard's suffix (`eu.shop` for `eu.shop.example.com`), or the
   * full host. Routing is unchanged, and certificates the edge already
   * holds for a removed name keep serving until their next reload or
   * renewal. The domain doctor's probe host is always allowed.
   *
   * @returns CustomDomainHostsResponse The saved host allowlist.
   * @throws ApiError
   */
  public static setDomainHosts({
    domain,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * The wildcard custom domain (e.g. `*.example.com`).
     */
    domain: string,
    requestBody: SetCustomDomainHostsRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<CustomDomainHostsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/domains/{domain}/hosts',
      path: {
        'domain': domain,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        422: `Not a wildcard domain, an invalid name, or more than 100 names (the problem carries \`limit\` and \`observed\`).`,
      },
    });
  }
  /**
   * Remove a wildcard domain's host allowlist.
   * Every name below the wildcard may hold a certificate again.
   * @returns void
   * @throws ApiError
   */
  public static clearDomainHosts({
    domain,
  }: {
    /**
     * The wildcard custom domain (e.g. `*.example.com`).
     */
    domain: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/domains/{domain}/hosts',
      path: {
        'domain': domain,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        422: `Only a wildcard custom domain has a host allowlist to remove.`,
      },
    });
  }
}
