/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { FlagEventsResponse } from '../models/FlagEventsResponse.js';
import type { IngestEventsRequest } from '../models/IngestEventsRequest.js';
import type { CancelablePromise } from '../../generated/core/CancelablePromise.js';
import { OpenAPI } from '../../generated/core/OpenAPI.js';
import { request as __request } from '../../generated/core/request.js';
export class AnalyticsService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * CORS preflight for browser analytics events.
   * Allows POST with Authorization and Content-Type from any origin; the POST itself checks the browser key's allowed origins.
   * @returns void
   * @throws ApiError
   */
  public static preflightAnalyticsEvents(): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'OPTIONS',
      url: '/v1/events',
    });
  }
  /**
   * Send analytics events with an ingest key.
   * Events from any backend (server key) or a browser (browser key, from its allowed origins). Each event names its customer by customer_id or customer_ref (the platform tenant's external reference); unknown customers are dropped. Names starting gregale. are reserved and counted invalid. A server key sent with an Origin header is refused. Accepted events count against the monthly event quota; browser events never feed experiments. Each key sends at most 20 batches a second.
   * @returns FlagEventsResponse What happened to each ingested event, and this month's event usage.
   * @throws ApiError
   */
  public static postAnalyticsEvents({
    requestBody,
  }: {
    requestBody: IngestEventsRequest,
  }): CancelablePromise<FlagEventsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/events',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
}
