/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AddTrustedSignerRequest } from '../models/AddTrustedSignerRequest.js';
import type { AppSecurityPostureResponse } from '../models/AppSecurityPostureResponse.js';
import type { AppSecurityRequest } from '../models/AppSecurityRequest.js';
import type { AppSecurityResponse } from '../models/AppSecurityResponse.js';
import type { AppStaticEgressIPResponse } from '../models/AppStaticEgressIPResponse.js';
import type { AppTrustedSignerListResponse } from '../models/AppTrustedSignerListResponse.js';
import type { SecurityQuarantineRecoveryRequest } from '../models/SecurityQuarantineRecoveryRequest.js';
import type { SecurityQuarantineRecoveryResponse } from '../models/SecurityQuarantineRecoveryResponse.js';
import type { SetAppStaticEgressIPRequest } from '../models/SetAppStaticEgressIPRequest.js';
import type { TrustedSigner } from '../models/TrustedSigner.js';
import type { CancelablePromise } from '../core/CancelablePromise.js';
import { OpenAPI } from '../core/OpenAPI.js';
import { request as __request } from '../core/request.js';
export class SecurityService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * Read the app security posture.
   * Customer-scoped, read-only configuration checks for an app. The
   * report never includes credentials, raw IP ranges, or edge-rule
   * action payloads. Findings are deterministic and include remediation
   * guidance suitable for CI and dashboards.
   *
   * @returns AppSecurityPostureResponse The app security posture.
   * @throws ApiError
   */
  public static getAppSecurity({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<AppSecurityPostureResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/security',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Configure app security enforcement (admin + MFA).
   * Operator-only surface for the per-app cosign signature-enforcement
   * flag and deploy-time posture policy. Mounted with
   * `authLimited → requireMFA → requireScope(ScopesAdminOnly...)`.
   * `security_policy=enforce` rejects new deploys while high-severity
   * configuration findings remain; live-image evidence findings remain
   * visible but do not block the replacement needed for recovery. `warn`
   * is advisory and `off` preserves historical behavior.
   *
   * Each field is optional; omitted fields are unchanged and supplied
   * fields are applied atomically.
   *
   * Audit event: `app.security_updated` carries old/new values.
   *
   * @returns AppSecurityResponse The updated flag state.
   * @throws ApiError
   */
  public static patchAppSecurity({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: AppSecurityRequest,
  }): CancelablePromise<AppSecurityResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/apps/{slug}/security',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        500: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Recover an app from image-scan quarantine.
   * Restores an app to active only when the selected deployment is live,
   * newer than the recorded security quarantine, uses a different image
   * digest, and carries complete digest-matched scan evidence with zero
   * HIGH, CRITICAL, or UNKNOWN findings. Every live canary deployment is
   * checked before traffic is restored. The transition is idempotent and
   * emits an audited security recovery event.
   * Requires deploy-write scope and MFA.
   *
   * @returns SecurityQuarantineRecoveryResponse The app was restored to active.
   * @throws ApiError
   */
  public static recoverAppSecurityQuarantine({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SecurityQuarantineRecoveryRequest,
  }): CancelablePromise<SecurityQuarantineRecoveryResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/security/recover',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        409: `The replacement deployment is not yet eligible for recovery.`,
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
   * Read the per-app static egress IP pin.
   * Returns the customer's pinned IPv4 + the audit timestamp +
   * the per-app quota cap (StaticEgressIPsPerApp, 1 in v1). A
   * Scale customer with no pin yet sees `ip=null`,
   * `set_at=null`, `plan_cap=1`, `plan_allowed=true`. Free /
   * Hobby / Pro return `plan_allowed=false` so the CLI can
   * render the upsell without a separate plan lookup.
   *
   * Mounted with the standard auth chain (no MFA, no admin
   * scope — the customer owns the pin).
   *
   * @returns AppStaticEgressIPResponse The current pin state.
   * @throws ApiError
   */
  public static getAppStaticEgressIp({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<AppStaticEgressIPResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/static-egress-ip',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        500: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Pin an IPv4 to the app's egress traffic (Scale-only).
   * Customer-supplied IPv4 from their own range. The host
   * bridge aliases the IP and a per-host postrouting
   * MASQUERADE sibling rewrites matching tenant source
   * traffic to the customer's IP. v1 limits:
   *
   * * Plan must be Scale (Plan.StaticEgressIPAllowed).
   * * IPv4-only (IPv6 is rejected at the DB CHECK).
   * * Not RFC1918, link-local, multicast, or /0.
   * * Per-app quota of 1 (StaticEgressIPsPerApp) — two apps
   * on the same account cannot pin the same IP.
   *
   * Sending `{"ip": "203.0.113.42", "set": true}` upserts
   * the pin. Sending `{"ip": "", "set": false}` clears
   * it. The DELETE verb below is a convenience wrapper
   * for the clear path.
   *
   * Audit event: `app.static_egress_ip_set` carries the
   * account/app/ip triple.
   *
   * @returns AppStaticEgressIPResponse The new pin state.
   * @throws ApiError
   */
  public static setAppStaticEgressIp({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: SetAppStaticEgressIPRequest,
  }): CancelablePromise<AppStaticEgressIPResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/static-egress-ip',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `Plan doesn't allow static egress IPs (Free / Hobby / Pro).
        Stable code: \`plan_static_egress_ip_not_allowed\`.
        `,
        403: `Per-app quota exceeded (another app on the same account
        already pins the same IP). Stable code:
        \`plan_static_egress_ip_quota\`.
        `,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        500: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Clear the per-app static egress IP pin.
   * Removes the apps.static_egress_ip pin and stamps
   * static_egress_ip_set_at=NULL. Survives replay across
   * scale-to-zero (the new pin state is read at wake time
   * and the per-host egress renderer is re-applied on
   * change).
   *
   * @returns void
   * @throws ApiError
   */
  public static clearAppStaticEgressIp({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/static-egress-ip',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        500: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * List the per-app trusted-publisher list (admin).
   * Lists every (signer_name, public_key_pem) row for this app. Admin-scoped; the wire form is the
   * base64-encoded DER SPKI bytes, NOT a PEM-armoured block.
   * Empty list is the EXPECTED state for any app with
   * require_signed=false. Mounted with `authLimited → requireMFA →
   * requireScope(ScopesAdminOnly...)`.
   *
   * @returns AppTrustedSignerListResponse The trusted-publisher list (may be empty).
   * @throws ApiError
   */
  public static listAppTrustedSigners({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<AppTrustedSignerListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/trusted_signers',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        500: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Onboard (or replace) a trusted publisher (admin + MFA).
   * Writes the (app_id, signer_name) row with the supplied base64-DER
   * blob. The API decodes the blob and persists it
   * verbatim; the image service mirrors the row to `/etc/faas/secrets/trusted-publishers/{name}.pem`
   * and refreshes its in-memory trust cache on `pg_notify('trusted_signer_changed')`.
   * PUT semantics: idempotent re-PUT replaces the previous blob.
   *
   * Audit event: `app.trusted_signer_added`.
   *
   * @returns TrustedSigner The onboarded trusted signer.
   * @throws ApiError
   */
  public static putAppTrustedSigner({
    slug,
    name,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Lower-case signer label. Matches the on-disk filename (without .pem) under /etc/faas/secrets/trusted-publishers/.
     */
    name: string,
    requestBody: AddTrustedSignerRequest,
  }): CancelablePromise<TrustedSigner> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/trusted_signers/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `trusted_signer_invalid (bytes out of [64,1024] range, non-ECDSA, non-P-256, etc).`,
        401: `code: unauthorized`,
        403: `Forbidden — admin scope required, OR plan_limit_trusted_signers when the per-app count would exceed the plan cap.`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        500: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
  /**
   * Offboard a trusted publisher (admin + MFA).
   * Deletes the (app_id, signer_name) row. 404 returns the canonical
   * `trusted_signer_not_found` Problem so `gregale trusted-publishers remove`
   * can treat absent rows as idempotent success.
   *
   * Audit event: `app.trusted_signer_removed`.
   *
   * @returns void
   * @throws ApiError
   */
  public static deleteAppTrustedSigner({
    slug,
    name,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Lower-case signer label. Matches the on-disk filename (without .pem) under /etc/faas/secrets/trusted-publishers/.
     */
    name: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/trusted_signers/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `trusted_signer_not_found — the (slug, name) row does not exist.`,
        500: `code: capacity — server-side error; retry with backoff.`,
      },
    });
  }
}
