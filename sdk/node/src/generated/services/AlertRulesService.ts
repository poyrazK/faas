/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AlertAnomalyPreviewResponse } from '../models/AlertAnomalyPreviewResponse.js';
import type { AlertDeliveryResponse } from '../models/AlertDeliveryResponse.js';
import type { AlertPresetResponse } from '../models/AlertPresetResponse.js';
import type { AlertRollback } from '../models/AlertRollback.js';
import type { AlertRuleResponse } from '../models/AlertRuleResponse.js';
import type { CreateAlertRuleRequest } from '../models/CreateAlertRuleRequest.js';
import type { CreateNotificationChannelRequest } from '../models/CreateNotificationChannelRequest.js';
import type { EnableAlertPresetRequest } from '../models/EnableAlertPresetRequest.js';
import type { NotificationChannelResponse } from '../models/NotificationChannelResponse.js';
import type { RotateAlertRuleSecretRequest } from '../models/RotateAlertRuleSecretRequest.js';
import type { RotateAlertRuleSecretResponse } from '../models/RotateAlertRuleSecretResponse.js';
import type { TestAlertPresetResponse } from '../models/TestAlertPresetResponse.js';
import type { TestNotificationChannelResponse } from '../models/TestNotificationChannelResponse.js';
import type { UpdateAlertRuleRequest } from '../models/UpdateAlertRuleRequest.js';
import type { UpdateNotificationChannelRequest } from '../models/UpdateNotificationChannelRequest.js';
import type { CancelablePromise } from '../core/CancelablePromise.js';
import { OpenAPI } from '../core/OpenAPI.js';
import { request as __request } from '../core/request.js';
export class AlertRulesService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * List the account's alert notification channels
   * Returns Slack, PagerDuty and email channels with their last delivery outcome. Destinations are shown as non-secret hints only.
   * @returns NotificationChannelResponse The account's channels.
   * @throws ApiError
   */
  public static listNotificationChannels(): CancelablePromise<Array<NotificationChannelResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/notification-channels',
      errors: {
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
      },
    });
  }
  /**
   * Add an alert notification channel
   * Slack takes an incoming-webhook URL on hooks.slack.com; PagerDuty takes an Events API v2 routing key and region; email may only address the account's own email. Secret destinations are sealed at rest and never returned.
   * @returns NotificationChannelResponse The channel was created.
   * @throws ApiError
   */
  public static createNotificationChannel({
    requestBody,
  }: {
    requestBody: CreateNotificationChannelRequest,
  }): CancelablePromise<NotificationChannelResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/notification-channels',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        409: `The account already has a channel with this name.`,
        422: `The account is at its channel cap; the problem carries limit and observed.`,
      },
    });
  }
  /**
   * Get one notification channel
   * Returns one channel with its last delivery outcome.
   * @returns NotificationChannelResponse The channel.
   * @throws ApiError
   */
  public static getNotificationChannel({
    id,
  }: {
    /**
     * Notification channel identifier returned when the channel was created.
     */
    id: string,
  }): CancelablePromise<NotificationChannelResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/notification-channels/{id}',
      path: {
        'id': id,
      },
      errors: {
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Rename a notification channel or replace its destination
   * Renames the channel or replaces its Slack webhook URL or PagerDuty routing key in place, so a leaked destination is rotated without unbinding the channel from its rules. The kind never changes; an email channel can only be renamed. A PagerDuty region changes only together with a new routing key. A new destination clears the channel's last error.
   * @returns NotificationChannelResponse The updated channel.
   * @throws ApiError
   */
  public static updateNotificationChannel({
    id,
    requestBody,
  }: {
    /**
     * Notification channel identifier returned when the channel was created.
     */
    id: string,
    requestBody: UpdateNotificationChannelRequest,
  }): CancelablePromise<NotificationChannelResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/notification-channels/{id}',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Delete a notification channel
   * Removes the channel; alert rules stop delivering to it. Refused with 409 notification_channel_in_use while the channel is the only destination of a rule (no webhook and no other channel), naming those rules.
   * @returns void
   * @throws ApiError
   */
  public static deleteNotificationChannel({
    id,
  }: {
    /**
     * Notification channel identifier returned when the channel was created.
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/notification-channels/{id}',
      path: {
        'id': id,
      },
      errors: {
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Send a test notification through a channel
   * Sends a clearly marked test message and records the outcome on the channel. Returns 200 whether or not the destination accepted it; delivered and error say which.
   * @returns TestNotificationChannelResponse The test outcome.
   * @throws ApiError
   */
  public static testNotificationChannel({
    id,
  }: {
    /**
     * Identifier of the channel to send the test notification through.
     */
    id: string,
  }): CancelablePromise<TestNotificationChannelResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/notification-channels/{id}/test',
      path: {
        'id': id,
      },
      errors: {
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * List recent automatic canary rollbacks.
   * Read-only, bounded to the 32 most recently updated production alert rollback actions for this owned app. Alert fires pin the exact active canary and serving predecessor. Binding blockers retry fresh evidence after APID restarts; deployment changes fail without retargeting.
   * @returns AlertRollback Recent alert rollback receipts, newest update first.
   * @throws ApiError
   */
  public static listAlertRollbacks({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<Array<AlertRollback>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/alert-rollbacks',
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Read one automatic canary rollback.
   * Read-only status for an immutable alert fire and deployment pair. Complete includes the audit committed with traffic restoration; blocked is pending recovery rather than completion. A failed target selection has no eligible pair and never selects one later.
   * @returns AlertRollback Durable alert rollback receipt.
   * @throws ApiError
   */
  public static getAlertRollback({
    slug,
    fire,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * UUID of the production alert delivery that captured this rollback.
     */
    fire: string,
  }): CancelablePromise<AlertRollback> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/alert-rollbacks/{fire}',
      path: {
        'slug': slug,
        'fire': fire,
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
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * List alert rules visible at this app.
   * Returns both app-scoped rules (app_id == <slug>) and
   * account-wide rules (app_id == ""). Account-wide rules
   * apply to every app on the account. With `environment` set to a
   * stage, returns that stage's rules instead.
   *
   * @returns AlertRuleResponse Alert rules on the account, filtered to those visible at this app.
   * @throws ApiError
   */
  public static listAlertRules({
    slug,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Project environment slug. Omitted or production lists production's rules; a stage's rules are its own.
     */
    environment?: string,
  }): CancelablePromise<Array<AlertRuleResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/alerts',
      path: {
        'slug': slug,
      },
      query: {
        'environment': environment,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: alert_rule_invalid | plan_alert_rules_not_allowed | plan_alert_rule_quota | image_egress_denied`,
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
   * Create an alert rule.
   * Plaintext webhook_secret arrives in the body, is sealed
   * via the host age recipient, and never appears in a
   * response. webhook_url is SSRF-guarded at write time
   * (loopback + metadata ranges denied).
   *
   * With `environment` set to a stage, the rule watches that stage's own
   * requests, errors, latency, cold starts or failed invocations, with
   * gt, gte, lt or lte and a webhook action. Other rules stay in
   * production. Stage rules answer 501 until the platform enables them.
   *
   * @returns AlertRuleResponse The new alert rule (carries the masked secret).
   * @throws ApiError
   */
  public static createAlertRule({
    slug,
    requestBody,
    idempotencyKey,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Alert rule payload. See CreateAlertRuleRequest.
     */
    requestBody: CreateAlertRuleRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
    /**
     * Project environment slug the rule belongs to. Omitted or production creates a production rule.
     */
    environment?: string,
  }): CancelablePromise<AlertRuleResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/alerts',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      query: {
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: alert_rule_invalid | plan_alert_rules_not_allowed | plan_alert_rule_quota | image_egress_denied`,
        401: `code: unauthorized`,
        402: `code: alert_rule_invalid | plan_alert_rules_not_allowed | plan_alert_rule_quota | image_egress_denied`,
        403: `code: plan_limit_apps | plan_limit_ram | plan_limit_concurrency | plan_min_instances_not_allowed | plan_limit_secrets | plan_cron_quota | app_layer_too_large | image_egress_denied`,
        404: `code: not_found`,
        409: `code: alert_rule_invalid | plan_alert_rules_not_allowed | plan_alert_rule_quota | image_egress_denied`,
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
   * Test a request-count, error-rate, or p95 latency anomaly rule on recent traffic.
   * Previews seven days of hourly checkpoints by default. An incident replay previews a selected two-hour period at one-minute resolution and groups breaches into incidents with notification eligibility. Either mode can compare a different multiplier. Request-count rules can compare a same-weekday baseline. Error-rate rules can compare a zero-baseline fallback. Error-rate and p95 latency rules use the live traffic and minimum-value guards. P95 uses successful requests only. An incident replay can also compare two-check recovery confirmation. The preview is read-only.
   * @returns AlertAnomalyPreviewResponse Historical checks and threshold breaches, with incidents for a minute-level replay.
   * @throws ApiError
   */
  public static previewAlertAnomaly({
    slug,
    comparison,
    threshold,
    windowSpec,
    metric = 'request_count',
    candidateThreshold,
    candidateBaseline,
    incidentReplayStart,
    environmentScope,
    cooldownMinutes,
    recoveryConfirmationChecks,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Direction in which the observed metric must cross the baseline multiplier.
     */
    comparison: 'above_baseline' | 'below_baseline',
    /**
     * Baseline multiplier for the selected comparison.
     */
    threshold: number,
    /**
     * Rolling window length at each checkpoint.
     */
    windowSpec: '5m' | '15m' | '1h' | '6h' | '24h' | '7d' | '15d',
    /**
     * Anomaly metric to replay. Error rate and p95 latency require above_baseline.
     */
    metric?: 'request_count' | 'error_rate_pct' | 'latency_p95_ms',
    /**
     * Optional second baseline multiplier for the same comparison and window.
     */
    candidateThreshold?: number,
    /**
     * Compare the same multiplier with a baseline experiment. same_weekday requires a 5m or 15m request_count window. zero_baseline_fallback requires an above_baseline error_rate_pct rule and tests a 5 percent and five-failure threshold when the qualified median is zero. Mutually exclusive with candidate_threshold.
     */
    candidateBaseline?: 'same_weekday' | 'zero_baseline_fallback',
    /**
     * Minute-aligned start of a completed two-hour period in the past week.
     */
    incidentReplayStart?: string,
    /**
     * Replay only this app's default or named project environment. Requires incident_replay_start. Omitted uses app-wide telemetry.
     */
    environmentScope?: string,
    /**
     * Minutes between eligible notifications for the same incident. Only supported with incident_replay_start and defaults to 15.
     */
    cooldownMinutes?: number,
    /**
     * Compare recovery after two consecutive healthy checks against the default one-check recovery. A skipped check clears the healthy streak. Requires incident_replay_start.
     */
    recoveryConfirmationChecks?: 2,
  }): CancelablePromise<AlertAnomalyPreviewResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/alerts/anomaly-preview',
      path: {
        'slug': slug,
      },
      query: {
        'metric': metric,
        'comparison': comparison,
        'threshold': threshold,
        'candidate_threshold': candidateThreshold,
        'candidate_baseline': candidateBaseline,
        'incident_replay_start': incidentReplayStart,
        'environment_scope': environmentScope,
        'cooldown_minutes': cooldownMinutes,
        'recovery_confirmation_checks': recoveryConfirmationChecks,
        'window_spec': windowSpec,
      },
      errors: {
        400: `code: alert_rule_invalid | plan_alert_rules_not_allowed | plan_alert_rule_quota | image_egress_denied`,
        401: `code: unauthorized`,
        402: `code: alert_rule_invalid | plan_alert_rules_not_allowed | plan_alert_rule_quota | image_egress_denied`,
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
   * Fetch one alert rule by id.
   * @returns AlertRuleResponse The alert rule.
   * @throws ApiError
   */
  public static getAlertRule({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<AlertRuleResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/alerts/{id}',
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
   * Partial-update an alert rule.
   * Every field is optional. metric cannot cross families
   * (e.g. error_rate_pct → failed_invocations) — returns
   * 400 alert_rule_invalid.
   *
   * @returns AlertRuleResponse The updated alert rule.
   * @throws ApiError
   */
  public static updateAlertRule({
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
    requestBody: UpdateAlertRuleRequest,
  }): CancelablePromise<AlertRuleResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/apps/{slug}/alerts/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: alert_rule_invalid | plan_alert_rules_not_allowed | plan_alert_rule_quota | image_egress_denied`,
        401: `code: unauthorized`,
        402: `code: alert_rule_invalid | plan_alert_rules_not_allowed | plan_alert_rule_quota | image_egress_denied`,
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
   * Delete an alert rule.
   * @returns void
   * @throws ApiError
   */
  public static deleteAlertRule({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/alerts/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: alert_rule_invalid | plan_alert_rules_not_allowed | plan_alert_rule_quota | image_egress_denied`,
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
   * Install a new webhook HMAC secret.
   * Seals the caller-supplied replacement and overwrites the row in place.
   * Cutover is immediate with no old-key overlap; install the replacement
   * in the receiver before calling. The plaintext is never returned.
   *
   * @returns RotateAlertRuleSecretResponse Rotation succeeded.
   * @throws ApiError
   */
  public static rotateAlertRuleSecret({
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
    requestBody: RotateAlertRuleSecretRequest,
  }): CancelablePromise<RotateAlertRuleSecretResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/alerts/{id}/rotate-secret',
      path: {
        'slug': slug,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        402: `code: alert_rule_invalid | plan_alert_rules_not_allowed | plan_alert_rule_quota | image_egress_denied`,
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
   * List recent alert_deliveries rows for one rule.
   * Returns the most-recent alert_deliveries rows for the rule,
   * newest-first. The default (include_test=false) hides test
   * rows; the operator pane is reachable via ?include_test=true.
   * IDOR-safe: a 404 is returned when the rule is on another
   * account (same posture as GET /v1/apps/{slug}/alerts/{id}).
   *
   * @returns AlertDeliveryResponse Recent deliveries, newest-first.
   * @throws ApiError
   */
  public static listAlertRuleDeliveries({
    slug,
    id,
    includeTest = false,
    limit = 50,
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
     * When true, also surface rows written by Dispatcher.DispatchTest
     * (the customer-facing "send test alert" path). Default false
     * hides test rows so the customer's recent-deliveries pane is
     * not polluted by every "send test alert" click. Operators can
     * flip the toggle for post-mortems; the production read stays
     * index-only via the partial index
     * alert_deliveries_rule_fired_production_idx.
     *
     */
    includeTest?: boolean,
    /**
     * Max rows to return. Clamped to 100.
     */
    limit?: number,
  }): CancelablePromise<Array<AlertDeliveryResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/alerts/{id}/deliveries',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'include_test': includeTest,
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
   * List the alert-preset catalog.
   * The catalog is intentionally small and bounded, so no pagination.
   * Rows whose enabled_in_catalog=false are returned with the
   * flag set so the dashboard can render "coming soon" — the
   * enable endpoint rejects them with 400 alert_preset_disabled.
   * Rows whose minimum_plan is above the caller's plan are
   * returned with enabled_in_catalog unchanged so the dashboard
   * can render an "upgrade to <plan>" hint per row.
   *
   * @returns AlertPresetResponse The catalog.
   * @throws ApiError
   */
  public static listAlertPresets(): CancelablePromise<Array<AlertPresetResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/alert-presets',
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
   * Instantiate a preset as an alert rule.
   * Clones the catalog row into a real alert_rules row the
   * caller owns from then on. The (metric, comparison,
   * threshold, window_spec, default_cooldown_minutes)
   * sextuple is pre-filled server-side; the caller supplies
   * webhook_url + webhook_secret (the delivery channel), an
   * optional safe-release action, and cooldown_minutes / enabled
   * overrides.
   *
   * Pre-loadApp gates fire in this order: 404 on missing
   * preset → 400 alert_preset_disabled on disabled-in-catalog
   * → 402 plan_alert_presets_not_allowed on below-minimum-plan
   * → 400 alert_preset_invalid on body shape → 400
   * image_egress_denied on the SSRF egress guard → 402
   * plan_alert_rules_not_allowed on the per-plan cap → 403
   * plan_alert_rule_quota on the per-app / per-account cap.
   *
   * @returns AlertRuleResponse The instantiated alert rule (carries the masked secret).
   * @throws ApiError
   */
  public static enableAlertPreset({
    slug,
    name,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Preset name (catalog key — see `listAlertPresets`).
     */
    name: string,
    requestBody: EnableAlertPresetRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<AlertRuleResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/alert-presets/{name}/enable',
      path: {
        'slug': slug,
        'name': name,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: alert_rule_invalid | plan_alert_rules_not_allowed | plan_alert_rule_quota | image_egress_denied`,
        401: `code: unauthorized`,
        402: `code: alert_rule_invalid | plan_alert_rules_not_allowed | plan_alert_rule_quota | image_egress_denied`,
        404: `code: not_found`,
        409: `code: alert_rule_invalid | plan_alert_rules_not_allowed | plan_alert_rule_quota | image_egress_denied`,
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
   * Form-POST sibling of enableAlertPreset for the dashboard.
   * Receives application/x-www-form-urlencoded payload from the
   * preset-grid form. Coerces the (webhook_url, webhook_secret)
   * pair into the same EnableAlertPresetRequest body the JSON
   * sibling expects, runs the same plan-tier gate, then 302-redirects
   * to /apps/{slug}?just_enabled={rule_id}. The web-cookie auth
   * path is sufficient — no MFA challenge (the JSON sibling
   * requires MFA via the public-auth middleware).
   *
   * @returns void
   * @throws ApiError
   */
  public static dashboardEnableAlertPreset({
    slug,
    name,
    formData,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Preset name (catalog key — same value the JSON sibling accepts at /v1/apps/{slug}/alert-presets/{name}/enable).
     */
    name: string,
    formData: EnableAlertPresetRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/dashboard/apps/{slug}/alert-presets/{name}/enable',
      path: {
        'slug': slug,
        'name': name,
      },
      formData: formData,
      mediaType: 'application/x-www-form-urlencoded',
      errors: {
        302: `Redirect to /apps/{slug}?just_enabled={rule_id}.`,
        400: `code: alert_rule_invalid | plan_alert_rules_not_allowed | plan_alert_rule_quota | image_egress_denied`,
        401: `code: unauthorized`,
        402: `code: alert_rule_invalid | plan_alert_rules_not_allowed | plan_alert_rule_quota | image_egress_denied`,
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
   * Send a synthetic test alert to the instantiated rule's webhook.
   * Test-fires the customer's instantiated alert_preset rule
   * against the webhook URL they configured at enable-time.
   * The synthetic Event body carries `payload.test = true`
   * so the customer's verifier can branch on the discriminator
   * (skip the production alert-write path, log to a quieter
   * channel, etc.) and a synthetic `observed` value JUST PAST
   * the preset's threshold — `threshold × 1.01` for `gt`
   * comparisons, `threshold × 0.99` for `lt` (a naive
   * threshold × 1.01 for `lt` would land on the wrong side of
   * the threshold; the handler's branch-swap is load-bearing).
   *
   * Pre-loadApp gates fire in this order: 404 on missing
   * preset → 400 alert_preset_disabled on disabled-in-catalog
   * → 402 plan_alert_presets_not_allowed on below-minimum-plan
   * → 404 preset_not_enabled when the customer has not yet
   * instantiated this preset for this app → 502 webhook
   * delivery failed after retry exhaustion.
   *
   * @returns TestAlertPresetResponse The test alert was delivered (any 2xx from the
   * customer's receiver). Note: 2xx-from-the-receiver is
   * the contract — the dispatcher's retry budget may span
   * multiple attempts before reporting success.
   *
   * @throws ApiError
   */
  public static testAlertPreset({
    slug,
    name,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Preset name (catalog key — same value the `listAlertPresets` and `enableAlertPreset` endpoints accept).
     */
    name: string,
    requestBody?: any,
  }): CancelablePromise<TestAlertPresetResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/alert-presets/{name}/test',
      path: {
        'slug': slug,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: alert_rule_invalid | plan_alert_rules_not_allowed | plan_alert_rule_quota | image_egress_denied`,
        401: `code: unauthorized`,
        402: `code: alert_rule_invalid | plan_alert_rules_not_allowed | plan_alert_rule_quota | image_egress_denied`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        502: `Webhook delivery failed after the dispatcher's retry
        budget (5 attempts, 2s/8s/32s/128s backoff). The audit
        log entry (\`alert_preset.test_sent\`) carries the
        \`delivery_status_code\` + \`delivery_attempts\` for the
        investigator; the customer's receiver likely rejected
        the request, was unreachable, or returned 5xx.
        `,
        503: `Webhook delivery failed after the dispatcher's retry
        budget (5 attempts, 2s/8s/32s/128s backoff). The audit
        log entry (\`alert_preset.test_sent\`) carries the
        \`delivery_status_code\` + \`delivery_attempts\` for the
        investigator; the customer's receiver likely rejected
        the request, was unreachable, or returned 5xx.
        Sent as 503 by the public edge.
        `,
      },
    });
  }
  /**
   * Form-POST sibling of testAlertPreset for the dashboard.
   * Receives the per-card "Send test alert" form submission
   * from the preset grid on /dashboard/apps/{slug}. No body
   * fields — the instantiated rule already carries the
   * webhook URL + secret. On success 302-redirects to
   * /apps/{slug}?test_alert=ok; on 4xx/5xx 302-redirects to
   * /apps/{slug}?test_alert=error so the template's flash
   * banner can render. Web-cookie auth is sufficient — no
   * MFA challenge.
   *
   * @returns void
   * @throws ApiError
   */
  public static dashboardTestAlertPreset({
    slug,
    name,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Preset name (catalog key — same value the JSON sibling accepts at /v1/apps/{slug}/alert-presets/{name}/test).
     */
    name: string,
    requestBody?: any,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/dashboard/apps/{slug}/alert-presets/{name}/test',
      path: {
        'slug': slug,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        302: `Redirect to /apps/{slug}?test_alert={ok|error}.`,
        400: `code: alert_rule_invalid | plan_alert_rules_not_allowed | plan_alert_rule_quota | image_egress_denied`,
        401: `code: unauthorized`,
        402: `code: alert_rule_invalid | plan_alert_rules_not_allowed | plan_alert_rule_quota | image_egress_denied`,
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
