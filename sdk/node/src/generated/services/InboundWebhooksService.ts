/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CreateInboundWebhookEndpointRequest } from '../models/CreateInboundWebhookEndpointRequest.js';
import type { InboundWebhookEndpointResponse } from '../models/InboundWebhookEndpointResponse.js';
import type { InboundWebhookReceiptResponse } from '../models/InboundWebhookReceiptResponse.js';
import type { OperationWebhookBindingResponse } from '../models/OperationWebhookBindingResponse.js';
import type { PutOperationWebhookBindingRequest } from '../models/PutOperationWebhookBindingRequest.js';
import type { PutWebhookWorkflowBindingRequest } from '../models/PutWebhookWorkflowBindingRequest.js';
import type { UpdateInboundWebhookEndpointRequest } from '../models/UpdateInboundWebhookEndpointRequest.js';
import type { WebhookWorkflowBindingResponse } from '../models/WebhookWorkflowBindingResponse.js';
import type { WebhookWorkflowReceiptResponse } from '../models/WebhookWorkflowReceiptResponse.js';
import type { WorkflowCallbackWebhookReceiptResponse } from '../models/WorkflowCallbackWebhookReceiptResponse.js';
import type { CancelablePromise } from '../core/CancelablePromise.js';
import { OpenAPI } from '../core/OpenAPI.js';
import { request as __request } from '../core/request.js';
export class InboundWebhooksService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * List durable inbound webhook endpoints for this app.
   * @returns InboundWebhookEndpointResponse The configured endpoints. Public route tokens are never returned.
   * @throws ApiError
   */
  public static listInboundWebhookEndpoints({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<Array<InboundWebhookEndpointResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/inbound-webhooks',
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
   * Create a provider-verified durable webhook endpoint.
   * Returns the public endpoint_url once. Gregale stores only a SHA-256
   * digest of its opaque token and an age/X25519-sealed provider signing
   * secret. Providers are Stripe and generic timestamped HMAC-SHA256 senders.
   * Generic secrets must contain at least 32 bytes of random material.
   * Hobby, Pro, and Scale plans are supported.
   *
   * @returns InboundWebhookEndpointResponse Endpoint created; copy endpoint_url into the provider now.
   * @throws ApiError
   */
  public static createInboundWebhookEndpoint({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateInboundWebhookEndpointRequest,
  }): CancelablePromise<InboundWebhookEndpointResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/inbound-webhooks',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: inbound_webhook_invalid for malformed endpoint configuration/body or a missing Stripe event id; code: inbound_webhook_bad_signature when Stripe-Signature does not verify.`,
        401: `code: unauthorized`,
        402: `code: plan_inbound_webhooks_not_allowed — the plan excludes durable inbound webhook ingress.`,
        403: `code: plan_inbound_webhook_quota — the app or account endpoint cap is reached.`,
        404: `code: not_found`,
        409: `code: inbound_webhook_invalid for malformed endpoint configuration/body or a missing Stripe event id; code: inbound_webhook_bad_signature when Stripe-Signature does not verify.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Fetch one durable inbound webhook endpoint.
   * @returns InboundWebhookEndpointResponse Endpoint metadata. The route token and signing secret are not returned.
   * @throws ApiError
   */
  public static getInboundWebhookEndpoint({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Inbound webhook endpoint ID.
     */
    id: string,
  }): CancelablePromise<InboundWebhookEndpointResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/inbound-webhooks/{id}',
      path: {
        'slug': slug,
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
   * Change delivery, enabled state, or rotate the provider secret.
   * @returns InboundWebhookEndpointResponse Updated endpoint metadata.
   * @throws ApiError
   */
  public static updateInboundWebhookEndpoint({
    slug,
    id,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Inbound webhook endpoint ID.
     */
    id: string,
    requestBody: UpdateInboundWebhookEndpointRequest,
  }): CancelablePromise<InboundWebhookEndpointResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/apps/{slug}/inbound-webhooks/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: inbound_webhook_invalid for malformed endpoint configuration/body or a missing Stripe event id; code: inbound_webhook_bad_signature when Stripe-Signature does not verify.`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Stop future ingress for this endpoint.
   * Already accepted invocation rows remain queued and deliverable.
   * @returns void
   * @throws ApiError
   */
  public static deleteInboundWebhookEndpoint({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Inbound webhook endpoint ID.
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/inbound-webhooks/{id}',
      path: {
        'slug': slug,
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
   * Route a verified Stripe endpoint to a published stored workflow.
   * One binding per endpoint, owned by the same app. expected_version is zero
   * for creation and the returned version for updates. take_over_delivery
   * must be true: bound endpoints start stored workflows instead of app delivery.
   * Callback and managed-operation bindings must be removed first.
   * Event types accept edge wildcards; filters use the existing event language.
   *
   * @returns WebhookWorkflowBindingResponse Saved binding with its new revision.
   * @throws ApiError
   */
  public static putWebhookWorkflowBinding({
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
     * Endpoint whose future verified events use this stored workflow binding.
     */
    id: string,
    /**
     * Explicit delivery takeover and published stored workflow selection.
     */
    requestBody: PutWebhookWorkflowBindingRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<WebhookWorkflowBindingResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/inbound-webhooks/{id}/workflow-binding',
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
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `Plan does not allow workflows.`,
        404: `code: not_found`,
        409: `Binding revision or routing mode conflict (webhook_workflow_conflict).`,
        413: `Request body exceeds 64 KiB.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Inspect an endpoint stored workflow binding.
   * Returns the current event selection and revision for this endpoint.
   * @returns WebhookWorkflowBindingResponse Current binding.
   * @throws ApiError
   */
  public static getWebhookWorkflowBinding({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Endpoint whose future verified events use this stored workflow binding.
     */
    id: string,
  }): CancelablePromise<WebhookWorkflowBindingResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/inbound-webhooks/{id}/workflow-binding',
      path: {
        'slug': slug,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Restore ordinary delivery for future webhook events.
   * Already accepted receipts retain their captured routing decision.
   * @returns void
   * @throws ApiError
   */
  public static deleteWebhookWorkflowBinding({
    slug,
    id,
    expectedVersion,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Endpoint whose future verified events use this stored workflow binding.
     */
    id: string,
    /**
     * Current binding revision returned by a previous read or update.
     */
    expectedVersion: number,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/inbound-webhooks/{id}/workflow-binding',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'expected_version': expectedVersion,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `Binding revision conflict (webhook_workflow_conflict).`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Route a verified endpoint to a customer operation.
   * One binding per endpoint, owned by the same app. The platform tenant is
   * the operation owner; it must be active and linked to the app through an
   * active tenant surface, and it is never derived from provider payload.
   * The named operation must exist on the environment's live deployment;
   * every event resolves it again and admission pins it. expected_version is
   * zero for creation and the returned version for updates.
   * take_over_delivery must be true. Stored workflow and managed exclusive
   * operation bindings must be removed first. An empty event_types list
   * admits every verified event; other types are acknowledged as ignored.
   *
   * mode signal starts nothing. Each event whose type a signals
   * entry maps is delivered as that operation event to the platform
   * tenant's active operations of the named definition whose subject
   * matches subject.id_from in the provider payload, at most 16 per event.
   * The subject type must equal the definition's subject type, the
   * definition must be a workflow, and its live workflow must wait for
   * every mapped event. event_types must be empty in this mode.
   *
   * @returns OperationWebhookBindingResponse Saved operation binding with its new revision.
   * @throws ApiError
   */
  public static putOperationWebhookBinding({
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
     * Endpoint whose future verified events start or signal customer operations.
     */
    id: string,
    /**
     * Explicit delivery takeover, operation, owner, mode and event selection.
     */
    requestBody: PutOperationWebhookBindingRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<OperationWebhookBindingResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/inbound-webhooks/{id}/operation-binding',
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
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `The platform tenant is suspended.`,
        404: `code: not_found`,
        409: `Binding revision (operation_webhook_binding_conflict) or routing mode conflict (inbound_webhook_routing_conflict).`,
        413: `Request body exceeds 16 KiB.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Inspect an endpoint's customer operation binding.
   * Returns the bound operation, owner, mode, event selection and revision.
   * @returns OperationWebhookBindingResponse Current operation binding for this endpoint.
   * @throws ApiError
   */
  public static getOperationWebhookBinding({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Endpoint whose future verified events start or signal customer operations.
     */
    id: string,
  }): CancelablePromise<OperationWebhookBindingResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/inbound-webhooks/{id}/operation-binding',
      path: {
        'slug': slug,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Stop starting customer operations from future webhook events.
   * Operations already admitted through the endpoint, and their event receipts, are retained.
   * @returns void
   * @throws ApiError
   */
  public static deleteOperationWebhookBinding({
    slug,
    id,
    expectedVersion,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Endpoint whose future verified events start or signal customer operations.
     */
    id: string,
    /**
     * Current operation binding revision returned by a previous read or update.
     */
    expectedVersion: number,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/inbound-webhooks/{id}/operation-binding',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'expected_version': expectedVersion,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        409: `Binding revision conflict (operation_webhook_binding_conflict).`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Inspect a verified provider event and its stored workflow admission.
   * Returns the captured decision and scheduler progress for a retained provider event.
   * @returns WebhookWorkflowReceiptResponse Receipt, routing status and admitted run ID when retained.
   * @throws ApiError
   */
  public static getWebhookWorkflowReceipt({
    slug,
    id,
    eventId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Endpoint that accepted the provider event being inspected.
     */
    id: string,
    /**
     * Stripe event ID returned in the verified provider receipt.
     */
    eventId: string,
  }): CancelablePromise<WebhookWorkflowReceiptResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/inbound-webhooks/{id}/workflow-receipts/{event_id}',
      path: {
        'slug': slug,
        'id': id,
        'event_id': eventId,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Verify and durably accept a Stripe or generic signed webhook.
   * This route does not use a Gregale bearer key. The opaque URL and the
   * provider signature are the trust boundary. For Stripe, the exact raw
   * body is verified against Stripe-Signature. Generic endpoints require
   * X-Gregale-Event-ID, X-Gregale-Event-Type, X-Gregale-Timestamp and
   * X-Gregale-Signature. The HMAC-SHA256 covers the timestamp, event ID,
   * event type and exact raw body; timestamps must be within five minutes.
   * An exact Stripe workflow callback binding completes its callback
   * durably instead of enqueuing an app invocation. Unmatched events keep
   * the ordinary invocation path.
   * Terminal callbacks are acknowledged as ignored after verification.
   * A stored-workflow-bound endpoint captures its published definition in durable
   * fanout work. Paused, unpublished or type-unmatched events are durably ignored;
   * content filters are evaluated by the scheduler. Provider retries return the
   * original receipt; changed content for the same event ID returns 409.
   * An operation-bound endpoint admits one customer operation per
   * provider event, owned by the binding's platform tenant, with input
   * {webhook: {endpoint, provider, event_id, event_type}, payload}. Closed
   * preview admission or an unavailable operation returns 503 with
   * Retry-After so the provider retries.
   *
   * @returns any Verified and durably accepted, duplicated, or ignored after callback closure.
   * @throws ApiError
   */
  public static receiveInboundWebhook({
    token,
    requestBody,
    stripeSignature,
    xGregaleEventId,
    xGregaleEventType,
    xGregaleTimestamp,
    xGregaleSignature,
  }: {
    /**
     * Opaque one-time-disclosed endpoint routing capability.
     */
    token: string,
    requestBody: Record<string, any>,
    /**
     * Required for Stripe endpoints; Stripe v1 timestamped HMAC signature over the exact request body.
     */
    stripeSignature?: string,
    /**
     * Required for generic endpoints; stable event ID of 1 to 256 visible ASCII bytes, with no spaces.
     */
    xGregaleEventId?: string,
    /**
     * Required for generic endpoints; exact event type matching ^[a-z][a-z0-9_.]{0,255}$.
     */
    xGregaleEventType?: string,
    /**
     * Required for generic endpoints; Unix timestamp in seconds.
     */
    xGregaleTimestamp?: string,
    /**
     * Required for generic endpoints; sha256= followed by the lowercase hex HMAC-SHA256 digest.
     */
    xGregaleSignature?: string,
  }): CancelablePromise<(WebhookWorkflowReceiptResponse | WorkflowCallbackWebhookReceiptResponse | InboundWebhookReceiptResponse)> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/hooks/{token}',
      path: {
        'token': token,
      },
      headers: {
        'Stripe-Signature': stripeSignature,
        'X-Gregale-Event-ID': xGregaleEventId,
        'X-Gregale-Event-Type': xGregaleEventType,
        'X-Gregale-Timestamp': xGregaleTimestamp,
        'X-Gregale-Signature': xGregaleSignature,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: inbound_webhook_invalid for malformed endpoint configuration/body or a missing Stripe event id; code: inbound_webhook_bad_signature when Stripe-Signature does not verify.`,
        404: `code: not_found`,
        409: `Changed content for a retained provider event ID (webhook_workflow_conflict).`,
        413: `code: inbound_webhook_too_large — the provider request body exceeds 1 MiB.`,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
}
