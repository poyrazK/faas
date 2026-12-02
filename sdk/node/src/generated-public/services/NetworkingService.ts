/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AppBlockedEgressResponse } from '../models/AppBlockedEgressResponse.js';
import type { ServiceCallerJWKSet } from '../models/ServiceCallerJWKSet.js';
import type { CancelablePromise } from '../../generated/core/CancelablePromise.js';
import { OpenAPI } from '../../generated/core/OpenAPI.js';
import { request as __request } from '../../generated/core/request.js';
export class NetworkingService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * Read the public keys used to verify service-caller assertions.
   * Unauthenticated, rate-limited JWKS containing only public Ed25519 keys.
   * Keys retired during node rotation remain listed for the 30-second
   * assertion lifetime. Cache responses only briefly and refresh on an
   * unknown `kid` before rejecting an otherwise valid assertion.
   *
   * @returns ServiceCallerJWKSet Current and rotation-grace verification keys.
   * @throws ApiError
   */
  public static getServiceCallerKeys(): CancelablePromise<ServiceCallerJWKSet> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/service-caller-keys',
      errors: {
        429: `Source-IP request limit exceeded.`,
        500: `The public verification key set could not be read safely.`,
      },
    });
  }
  /**
   * List outbound connections the egress policy blocked.
   * Returns the destinations the app's instances tried to reach and the
   * egress policy blocked, grouped by address, port and protocol, most
   * recently blocked first. Each destination carries a `reason`, a
   * plain-language `detail`, a `fix`, and when a setting would allow it
   * the CLI command that changes that setting (`fix_command`).
   *
   * The platform records the destination of a blocked attempt, not the
   * rule that blocked it; the reason is inferred from the destination
   * and the app's current egress settings. Repeats from one instance
   * within 10 minutes are logged once. ICMP is not recorded.
   *
   * A `since` beyond 7 days or a `limit` above 200 is refused with the
   * limit and the value sent.
   *
   * @returns AppBlockedEgressResponse Blocked destinations in the window.
   * @throws ApiError
   */
  public static getAppBlockedEgress({
    slug,
    since,
    limit,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * How far back to look, such as `1h`, `24h` or `7d`. Default `24h`, at most `7d`.
     */
    since?: string,
    /**
     * Most destinations to return. Default 50, at most 200.
     */
    limit?: number,
  }): CancelablePromise<AppBlockedEgressResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/egress/blocked',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        404: `code: app_not_found — slug does not exist for the authenticated account.`,
        503: `Blocked connection history is temporarily unavailable.`,
      },
    });
  }
}
