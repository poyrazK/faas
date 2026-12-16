/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CreateEmailDomainRequest } from '../models/CreateEmailDomainRequest.js';
import type { EmailBinding } from '../models/EmailBinding.js';
import type { EmailDomain } from '../models/EmailDomain.js';
import type { EmailMessage } from '../models/EmailMessage.js';
import type { EmailSuppressionRequest } from '../models/EmailSuppressionRequest.js';
import type { EmailSuppressionStatus } from '../models/EmailSuppressionStatus.js';
import type { EmailUsage } from '../models/EmailUsage.js';
import type { ListEmailBindingsResponse } from '../models/ListEmailBindingsResponse.js';
import type { ListEmailDomainsResponse } from '../models/ListEmailDomainsResponse.js';
import type { ListEmailEventsResponse } from '../models/ListEmailEventsResponse.js';
import type { ListEmailMessagesResponse } from '../models/ListEmailMessagesResponse.js';
import type { ListEmailSuppressionsResponse } from '../models/ListEmailSuppressionsResponse.js';
import type { SendEmailBatchRequest } from '../models/SendEmailBatchRequest.js';
import type { SendEmailBatchResponse } from '../models/SendEmailBatchResponse.js';
import type { SendEmailRequest } from '../models/SendEmailRequest.js';
import type { CancelablePromise } from '../core/CancelablePromise.js';
import { OpenAPI } from '../core/OpenAPI.js';
import { request as __request } from '../core/request.js';
export class EmailService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * List sending domains.
   * The account's email sending domains, oldest first. Preview.
   * @returns ListEmailDomainsResponse One page of domains.
   * @throws ApiError
   */
  public static listEmailDomains({
    limit,
    after,
  }: {
    /**
     * Items per page (default 50).
     */
    limit?: number,
    /**
     * The previous page's next cursor.
     */
    after?: string,
  }): CancelablePromise<ListEmailDomainsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/email/domains',
      query: {
        'limit': limit,
        'after': after,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Add a sending domain.
   * Adds a domain and returns the DNS records to publish: a verification
   * TXT record, DKIM CNAMEs, the bounce subdomain's MX and SPF records and
   * an optional DMARC record. Requires deploy write scope, MFA and a
   * verified account email.
   *
   * @returns EmailDomain The new domain and its DNS records.
   * @throws ApiError
   */
  public static createEmailDomain({
    requestBody,
  }: {
    requestBody: CreateEmailDomainRequest,
  }): CancelablePromise<EmailDomain> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/email/domains',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read a sending domain and its DNS records.
   * The domain, its verification status and the DNS records it needs.
   * @returns EmailDomain The domain.
   * @throws ApiError
   */
  public static getEmailDomain({
    id,
  }: {
    /**
     * ID of the sending domain.
     */
    id: string,
  }): CancelablePromise<EmailDomain> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/email/domains/{id}',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Stop sending from a domain.
   * Disables the domain; new sends from it are refused.
   * @returns void
   * @throws ApiError
   */
  public static deleteEmailDomain({
    id,
  }: {
    /**
     * ID of the sending domain.
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/email/domains/{id}',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Check a domain's DNS records now.
   * Looks up the domain's DNS records and marks it verified when they are all published.
   * @returns EmailDomain The domain after the check.
   * @throws ApiError
   */
  public static verifyEmailDomain({
    id,
  }: {
    /**
     * ID of the sending domain.
     */
    id: string,
  }): CancelablePromise<EmailDomain> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/email/domains/{id}/verify',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Set up the account's Gregale test domain.
   * Returns the account's test domain, creating it on first use. It needs
   * no DNS records and sends only to the account's own verified address,
   * at most 50 emails a day.
   *
   * @returns EmailDomain The test domain.
   * @throws ApiError
   */
  public static createEmailTestDomain(): CancelablePromise<EmailDomain> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/email/test-domain',
      errors: {
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List messages newest first.
   * The message log, newest first, with each recipient's delivery status.
   * @returns ListEmailMessagesResponse One page of messages.
   * @throws ApiError
   */
  public static listEmailMessages({
    limit,
    after,
    status,
  }: {
    /**
     * Items per page (default 50).
     */
    limit?: number,
    /**
     * The previous page's next cursor.
     */
    after?: string,
    /**
     * Keep messages with a recipient in this status.
     */
    status?: 'queued' | 'claimed' | 'submitting' | 'submitted' | 'accepted' | 'bounced' | 'complained' | 'suppressed' | 'failed' | 'uncertain' | 'deferred' | 'cancelled' | 'expired',
  }): CancelablePromise<ListEmailMessagesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/email/messages',
      query: {
        'limit': limit,
        'after': after,
        'status': status,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Send one message.
   * Admits one message to up to 10 recipients from an address on a
   * verified domain. Each recipient is one email against the plan's
   * monthly allowance. Send the same Idempotency-Key when retrying.
   * Refusals: 403 email_paused, email_held or email_test_recipient; 429
   * email_allowance_reached, email_daily_ramp, email_test_limit or
   * email_rate_limited.
   *
   * @returns EmailMessage The admitted message and its recipients.
   * @throws ApiError
   */
  public static sendEmail({
    requestBody,
    idempotencyKey,
  }: {
    requestBody: SendEmailRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<EmailMessage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/email/messages',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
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
   * Send up to 100 messages.
   * Admits each message in order and reports each outcome; a refused
   * message does not stop the rest. Every message carries its own
   * idempotency_key, so retrying the whole batch sends nothing twice. At
   * most 100 messages and 4 MiB.
   *
   * @returns SendEmailBatchResponse One result per message, in request order.
   * @throws ApiError
   */
  public static sendEmailBatch({
    requestBody,
  }: {
    requestBody: SendEmailBatchRequest,
  }): CancelablePromise<SendEmailBatchResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/email/batch',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read a message and its recipients.
   * The message and each recipient's current delivery status.
   * @returns EmailMessage The message.
   * @throws ApiError
   */
  public static getEmailMessage({
    id,
  }: {
    /**
     * ID of the message.
     */
    id: string,
  }): CancelablePromise<EmailMessage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/email/messages/{id}',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List a message's delivery events.
   * Every delivery event of the message's recipients, oldest first.
   * @returns ListEmailEventsResponse The events.
   * @throws ApiError
   */
  public static listEmailEvents({
    id,
  }: {
    /**
     * ID of the message.
     */
    id: string,
  }): CancelablePromise<ListEmailEventsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/email/messages/{id}/events',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read this month's email use and sending standing.
   * Emails sent this UTC month against the plan's allowance, today's limit, pending mail and the sending standing.
   * @returns EmailUsage The usage.
   * @throws ApiError
   */
  public static getEmailUsage(): CancelablePromise<EmailUsage> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/email/usage',
      errors: {
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List an app's keyless email bindings.
   * The environments whose deployments of the app may send email with a gregale:email workload token.
   * @returns ListEmailBindingsResponse The bindings.
   * @throws ApiError
   */
  public static listEmailBindings({
    app,
  }: {
    /**
     * Slug of the app whose bindings to list.
     */
    app: string,
  }): CancelablePromise<ListEmailBindingsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/email/bindings',
      query: {
        'app': app,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Bind email to an app in one environment.
   * Lets the app's deployments in the environment send email with a gregale:email workload token instead of an API key. Idempotent.
   * @returns EmailBinding The binding already existed.
   * @throws ApiError
   */
  public static putEmailBinding({
    app,
    environment,
  }: {
    /**
     * Slug of the app that sends.
     */
    app: string,
    /**
     * The environment; production and default both name the production lane.
     */
    environment: string,
  }): CancelablePromise<EmailBinding> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/email/bindings/{app}/{environment}',
      path: {
        'app': app,
        'environment': environment,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Remove an app's email binding in one environment.
   * The app's workload tokens from that environment stop sending at once.
   * @returns void
   * @throws ApiError
   */
  public static deleteEmailBinding({
    app,
    environment,
  }: {
    /**
     * Slug of the app that sends.
     */
    app: string,
    /**
     * The environment; production and default both name the production lane.
     */
    environment: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/email/bindings/{app}/{environment}',
      path: {
        'app': app,
        'environment': environment,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List suppressed addresses.
   * Addresses email skips, in address order.
   * @returns ListEmailSuppressionsResponse One page of suppressions.
   * @throws ApiError
   */
  public static listEmailSuppressions({
    limit,
    after,
  }: {
    /**
     * Items per page (default 50).
     */
    limit?: number,
    /**
     * The previous page's next cursor.
     */
    after?: string,
  }): CancelablePromise<ListEmailSuppressionsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/email/suppressions',
      query: {
        'limit': limit,
        'after': after,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Stop sending to an address.
   * Suppresses an address (reason manual). The address is in the body so it stays out of URLs and logs.
   * @returns EmailSuppressionStatus The address's suppression.
   * @throws ApiError
   */
  public static addEmailSuppression({
    requestBody,
    idempotencyKey,
  }: {
    requestBody: EmailSuppressionRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<EmailSuppressionStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/email/suppressions',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Send to a suppressed address again.
   * Releases a bounce or manual suppression. A spam complaint is never
   * released (409 email_suppression_protected); an address that is not
   * suppressed is 404.
   *
   * @returns EmailSuppressionStatus The address's suppression after the release.
   * @throws ApiError
   */
  public static releaseEmailSuppression({
    requestBody,
    idempotencyKey,
  }: {
    requestBody: EmailSuppressionRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<EmailSuppressionStatus> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/email/suppressions/release',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
        409: `code: conflict`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
}
