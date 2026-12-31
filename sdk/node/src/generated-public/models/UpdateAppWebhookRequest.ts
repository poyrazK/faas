/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AppWebhookDataChange } from './AppWebhookDataChange.js';
/**
 * Partial update of an existing webhook subscription. Every
 * field is optional — the handler merges the supplied fields
 * onto the current row. omit a field to leave it unchanged.
 *
 */
export type UpdateAppWebhookRequest = {
  target_url?: string;
  webhook_secret?: string;
  /**
   * Replacement event selection; an empty array restores standard platform events. Include app.health.changed to opt into health notifications.
   */
  event_filter?: Array<'operation.effect' | 'app.parked' | 'app.woken' | 'deployment.live' | 'deployment.failed' | 'rollout.completed' | 'rollout.aborted' | 'release.notes.ready' | 'rollout.investigation.ready' | 'rollout.outcome.recorded' | 'job.finished' | 'postgres.backup.first_run.finished' | 'postgres.backup.first_run.overdue' | 'postgres.backup.schedule_recovery.finished' | 'postgres.promotion.query_regressed' | 'operation.finished' | 'outbound.ai_budget.threshold' | 'outbound.ai_quality.drift' | 'issue.created' | 'issue.assigned' | 'issue.resolved' | 'issue.reopened' | 'issue.ignored' | 'issue.regressed' | 'issue.impact_threshold_reached' | 'issue.frequency_threshold_reached' | 'issue.compound_threshold_reached' | 'issue.tracker_sync.attention' | 'issue.tracker_sync.recovered' | 'debug.regression.detected' | 'debug.regression.resolved' | 'routes.requirements.violated' | 'routes.requirements.recovered' | 'routes.requirements.changed' | 'routes.health.blocked' | 'routes.health.resumed' | 'routes.health.aborted' | 'routes.monitor.violated' | 'routes.monitor.escalated' | 'routes.monitor.recovered' | 'routes.insight.detected' | 'routes.insight.resolved' | 'workflow.finished' | 'stored_workflow.paused' | 'app.health.changed' | 'event_recovery.completed' | 'event_recovery.cancelled' | 'event_recovery.expired' | 'profile.route_regressed' | 'profile.route_recovered' | 'profile.capture_ready' | 'deployment.event_loss_detected' | 'deployment.event_execution_failed' | 'deployment.event_routing_drift_detected' | 'deployment.event_routing_restored' | 'deployment.event_routing_receipt_updated' | 'deployment.event_routing_recovery_finished' | 'deployment.event_routing_retry_batch_finished' | 'deployment.event_routing_retry_handler_finished' | 'deployment.event_routing_handler_retry_selection_finished' | 'deployment.event_routing_handler_retry_protection_expiring' | 'profile.capture_oom_linked' | 'event_recovery.execution_finished' | 'realtime.channel.published' | 'event_recovery.execution_attention' | 'stored_workflow.recovery_review_ready' | 'stored_workflow.recovery_review_finished' | 'stored_workflow.recovery_policy_paused' | 'stored_workflow.recovery_queue_blocked' | 'stored_workflow.recovery_health_alert' | 'stored_workflow.recovery_health_recovered' | 'stored_workflow.recovery_polling_status' | 'data_api.change'>;
  retry_policy?: 'default' | 'aggressive' | 'none';
  /**
   * Wire envelope for future deliveries; existing delivery rows are unchanged. Switching to datadog requires a new webhook_secret holding the Datadog API key.
   */
  delivery_format?: 'json' | 'cloudevents' | 'datadog';
  enabled?: boolean;
  data_change?: AppWebhookDataChange;
};

