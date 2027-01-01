/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AppWebhookDataChange } from './AppWebhookDataChange.js';
/**
 * An outbound webhook subscription. Carries the masked HMAC secret;
 * the sealed ciphertext is server-side only.
 *
 */
export type AppWebhookResponse = {
  id: string;
  app_id: string;
  account_id: string;
  target_url: string;
  webhook_secret_sealed_masked: '***';
  /**
   * Subscribed events; an empty filter selects standard platform events. app.health.changed and data_api.change require explicit selection.
   */
  event_filter: Array<'operation.effect' | 'app.parked' | 'app.woken' | 'deployment.live' | 'deployment.failed' | 'rollout.completed' | 'rollout.aborted' | 'release.notes.ready' | 'rollout.investigation.ready' | 'rollout.outcome.recorded' | 'job.finished' | 'postgres.backup.first_run.finished' | 'postgres.backup.first_run.overdue' | 'postgres.backup.schedule_recovery.finished' | 'postgres.promotion.query_regressed' | 'operation.finished' | 'outbound.ai_budget.threshold' | 'outbound.ai_quality.drift' | 'issue.created' | 'issue.assigned' | 'issue.resolved' | 'issue.reopened' | 'issue.ignored' | 'issue.regressed' | 'issue.impact_threshold_reached' | 'issue.frequency_threshold_reached' | 'issue.compound_threshold_reached' | 'issue.tracker_sync.attention' | 'issue.tracker_sync.recovered' | 'debug.regression.detected' | 'debug.regression.resolved' | 'routes.requirements.violated' | 'routes.requirements.recovered' | 'routes.requirements.changed' | 'routes.health.blocked' | 'routes.health.resumed' | 'routes.health.aborted' | 'routes.monitor.violated' | 'routes.monitor.escalated' | 'routes.monitor.recovered' | 'routes.insight.detected' | 'routes.insight.resolved' | 'workflow.finished' | 'stored_workflow.paused' | 'app.health.changed' | 'event_recovery.completed' | 'event_recovery.cancelled' | 'event_recovery.expired' | 'profile.route_regressed' | 'profile.route_recovered' | 'profile.capture_ready' | 'deployment.event_loss_detected' | 'deployment.event_execution_failed' | 'deployment.event_routing_drift_detected' | 'deployment.event_routing_restored' | 'deployment.event_routing_receipt_updated' | 'deployment.event_routing_recovery_finished' | 'deployment.event_routing_retry_batch_finished' | 'deployment.event_routing_retry_handler_finished' | 'deployment.event_routing_handler_retry_selection_finished' | 'deployment.event_routing_handler_retry_protection_expiring' | 'profile.capture_oom_linked' | 'event_recovery.execution_finished' | 'realtime.channel.published' | 'event_recovery.execution_attention' | 'stored_workflow.recovery_review_ready' | 'stored_workflow.recovery_review_finished' | 'stored_workflow.recovery_policy_paused' | 'stored_workflow.recovery_queue_blocked' | 'stored_workflow.recovery_health_alert' | 'stored_workflow.recovery_health_recovered' | 'stored_workflow.recovery_polling_status' | 'data_api.change'>;
  retry_policy: 'default' | 'aggressive' | 'none';
  delivery_format: 'json' | 'cloudevents' | 'datadog';
  enabled: boolean;
  created_at: string;
  updated_at: string;
  data_change?: AppWebhookDataChange;
};

