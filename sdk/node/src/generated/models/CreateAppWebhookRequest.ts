/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AppWebhookDataChange } from './AppWebhookDataChange.js';
/**
 * Subscribe a target URL to events emitted by the app. The
 * webhook_secret is HMAC-SHA256 sealed at rest with the host
 * X25519 recipient (namespace `APP_WEBHOOK`).
 *
 */
export type CreateAppWebhookRequest = {
  target_url: string;
  webhook_secret: string;
  /**
   * Events to subscribe to; omit or leave empty for standard platform events. Select app.health.changed explicitly to enable health notifications, and data_api.change with data_change for Data API row changes.
   */
  event_filter?: Array<'operation.effect' | 'app.parked' | 'app.woken' | 'deployment.live' | 'deployment.failed' | 'rollout.completed' | 'rollout.aborted' | 'release.notes.ready' | 'rollout.investigation.ready' | 'rollout.outcome.recorded' | 'job.finished' | 'postgres.backup.first_run.finished' | 'postgres.backup.first_run.overdue' | 'postgres.backup.schedule_recovery.finished' | 'postgres.promotion.query_regressed' | 'operation.finished' | 'usage_statement.finalized' | 'consumer.usage_threshold' | 'consumer.signed_up' | 'consumer.plan_changed' | 'consumer.closed' | 'consumer.member_joined' | 'consumer.member_removed' | 'mcp.contract.changed' | 'outbound.ai_budget.threshold' | 'outbound.ai_quality.drift' | 'issue.created' | 'issue.assigned' | 'issue.resolved' | 'issue.reopened' | 'issue.ignored' | 'issue.regressed' | 'issue.impact_threshold_reached' | 'issue.frequency_threshold_reached' | 'issue.compound_threshold_reached' | 'issue.tracker_sync.attention' | 'issue.tracker_sync.recovered' | 'debug.regression.detected' | 'debug.regression.resolved' | 'routes.requirements.violated' | 'routes.requirements.recovered' | 'routes.requirements.changed' | 'routes.health.blocked' | 'routes.health.resumed' | 'routes.health.aborted' | 'routes.monitor.violated' | 'routes.monitor.escalated' | 'routes.monitor.recovered' | 'routes.insight.detected' | 'routes.insight.resolved' | 'workflow.finished' | 'stored_workflow.paused' | 'realtime.inbox.acknowledged' | 'realtime.inbox.gap' | 'realtime.inbox.fallback_required' | 'realtime.message.read' | 'realtime.notification.sent' | 'realtime.notification.failed' | 'realtime.notification.expired' | 'realtime.notification.cancelled' | 'realtime.notification.superseded' | 'realtime.schedule.published' | 'realtime.schedule.failed' | 'realtime.schedule.skipped' | 'app.health.changed' | 'event_recovery.completed' | 'event_recovery.cancelled' | 'event_recovery.expired' | 'profile.route_regressed' | 'profile.route_recovered' | 'profile.capture_ready' | 'deployment.event_loss_detected' | 'deployment.event_execution_failed' | 'deployment.event_routing_drift_detected' | 'deployment.event_routing_restored' | 'deployment.event_routing_receipt_updated' | 'deployment.event_routing_recovery_finished' | 'deployment.event_routing_retry_batch_finished' | 'deployment.event_routing_retry_handler_finished' | 'deployment.event_routing_handler_retry_selection_finished' | 'deployment.event_routing_handler_retry_protection_expiring' | 'profile.capture_oom_linked' | 'event_recovery.execution_finished' | 'realtime.channel.published' | 'realtime.channel.acknowledged' | 'realtime.consumer_group.dead_lettered' | 'realtime.consumer_group.dead_letter_expiring' | 'realtime.consumer_group.delivery_expired' | 'realtime.consumer_group.worker_lost' | 'realtime.consumer_group.worker_recovered' | 'realtime.consumer_group.circuit_opened' | 'realtime.consumer_group.circuit_half_open' | 'realtime.consumer_group.circuit_closed' | 'realtime.replay_job.completed' | 'realtime.replay_job.cancelled' | 'realtime.replay_job.processing_failed' | 'realtime.consumer_group.lag_exceeded' | 'realtime.consumer_group.lag_recovered' | 'event_recovery.execution_attention' | 'stored_workflow.recovery_review_ready' | 'stored_workflow.recovery_review_finished' | 'stored_workflow.recovery_policy_paused' | 'stored_workflow.recovery_queue_blocked' | 'stored_workflow.recovery_health_alert' | 'stored_workflow.recovery_health_recovered' | 'stored_workflow.recovery_polling_status' | 'data_api.change'>;
  retry_policy?: 'default' | 'aggressive' | 'none';
  /**
   * Wire envelope. json preserves the legacy Gregale body; cloudevents opts into CloudEvents 1.0 structured mode; datadog posts Datadog Events API bodies to a Datadog Events endpoint and sends webhook_secret as DD-API-KEY, for deployment and rollout events only.
   */
  delivery_format?: 'json' | 'cloudevents' | 'datadog';
  enabled?: boolean;
  data_change?: AppWebhookDataChange;
};

