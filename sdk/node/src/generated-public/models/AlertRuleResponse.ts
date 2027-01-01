/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AlertAnomalyEvaluation } from './AlertAnomalyEvaluation.js';
import type { AlertObservationCoverage } from './AlertObservationCoverage.js';
import type { AlertObservedIncident } from './AlertObservedIncident.js';
/**
 * A customer-configurable alert rule. Carries the masked webhook
 * secret; the sealed ciphertext is server-side only.
 *
 */
export type AlertRuleResponse = {
  /**
   * The rule records observations on the normal evaluation schedule.
   */
  observe_only?: boolean;
  /**
   * Consecutive healthy checks required to recover.
   */
  recovery_confirmation_checks?: number;
  /**
   * Environment observed by this rule when scoped.
   */
  environment_scope?: string;
  /**
   * Latest observation-only incidents, most recent first. Included in the individual rule response.
   */
  observed_incidents?: Array<AlertObservedIncident>;
  observation_coverage?: AlertObservationCoverage;
  /**
   * Immutable readiness environment selector. Omitted or empty means every environment; default selects only default. Valid only for mcp_readiness_unhealthy.
   */
  mcp_readiness_scope?: string;
  /**
   * MCP protocol alerts only. Minimum observations in every rolling window; defaults to 20 on create. Latency uses measured executions. Omit for other metrics.
   */
  mcp_min_calls?: number;
  /**
   * MCP protocol alerts only. Continuous breach duration sampled every 30 seconds; defaults to 10 on create. Missing observations interrupt eligibility. Webhook action, app scope, gt/gte and windows 5m/15m/1h are required. Error thresholds are percent (0..100), execution p95 thresholds are milliseconds (0..300000).
   */
  mcp_for_minutes?: number;
  /**
   * Immutable subscription selector. Required only for event consumer metrics; webhook action and windows up to 24h are required.
   */
  event_subscription_id?: string;
  /**
   * Edge rule selector. Required for cache_refresh_wakes and must reference a cache rule on the app. Edge-rule hit metrics may omit it to count all app rules.
   */
  edge_rule_id?: string;
  /**
   * Configured completed-release rollback eligibility window in seconds; 0 is disabled. Acceptance requires deployment-specific error_rate_pct or boot_failures evidence, a gt or gte comparison, and recorded predecessor lineage.
   */
  post_deploy_rollback_window_seconds?: number;
  /**
   * The webhook also receives a signed alert.resolved event when the rule recovers. Omitted when false.
   */
  notify_resolved?: boolean;
  id: string;
  /**
   * Pinned app id. Empty string = account-wide rule.
   */
  app_id: string;
  /**
   * The stage the rule belongs to. Omitted for production.
   */
  environment_id?: string;
  name: string;
  enabled: boolean;
  /**
   * MCP task age reads a fresh app gauge in seconds and degrades when unavailable; mcp_tasks_metrics_stale is 1 when either task gauge is missing, stale, or invalid. Min=0 worker apps also require a fresh observer heartbeat with value 1. mcp_task_promotion_hold_age_seconds reads the oldest active hold directly from state (seconds, zero with no holds); its alerts support webhook action only.
   */
  metric: 'error_rate_pct' | 'latency_p50_ms' | 'latency_p95_ms' | 'latency_p99_ms' | 'cold_start_pct' | 'request_count' | 'failed_invocations' | 'api_up' | 'account_spend_eur' | 'deployment_failed' | 'cert_expiry_seconds' | 'cert_issuance_failed' | 'queue_depth' | 'new_error_fingerprint' | 'cold_wake_rate_pct' | 'daily_cost_cents' | 'slo_burn_rate' | 'pre_auth_target_threshold' | 'pre_auth_target_signal_gap_pct' | 'mcp_tasks_oldest_age_seconds' | 'mcp_tasks_metrics_stale' | 'mcp_task_promotion_hold_age_seconds' | 'mcp_policy_unconverged_gateways' | 'mcp_policy_unverified' | 'mcp_protocol_error_rate_pct' | 'mcp_protocol_execution_p95_ms' | 'mcp_readiness_unhealthy' | 'mcp_catalog_drift' | 'mcp_catalog_monitor_unavailable' | 'mcp_oauth_reauthorization_required' | 'mcp_oauth_renewal_failed' | 'mcp_oauth_retirement_expiring' | 'mcp_oauth_issuance_unknown' | 'pre_auth_pressure' | 'edge_validation_failures' | 'edge_rejections' | 'edge_waf_detections' | 'event_pending_recipients' | 'event_oldest_pending_seconds' | 'event_retry_rate_per_second' | 'event_terminal_failure_pct' | 'event_routing_latency_p95_seconds' | 'event_paused_seconds' | 'event_drain_rate_per_second' | 'event_execution_dead_letters' | 'event_execution_dead_letter_rate_per_second' | 'event_handler_failure_pct' | 'event_completion_latency_p95_seconds' | 'event_recovery_stalled_jobs' | 'event_recovery_expiring_jobs' | 'event_recovery_capacity_wait_jobs' | 'event_recovery_execution_waiting_jobs' | 'event_recovery_execution_prolonged_wait_jobs' | 'event_recovery_execution_unknown_jobs' | 'event_recovery_execution_retention_risk_jobs' | 'event_recovery_notification_admission_overdue_jobs' | 'event_recovery_notification_admission_dead_jobs' | 'event_recovery_notification_admission_unknown_jobs' | 'event_recovery_notification_admission_no_receivers_jobs' | 'event_recovery_notification_execution_overdue_jobs' | 'event_recovery_notification_execution_dead_jobs' | 'event_recovery_notification_execution_unknown_jobs' | 'event_recovery_notification_execution_no_receivers_jobs' | 'event_retention_expiring_receipts' | 'event_storage_utilization_pct' | 'workflow_failures' | 'workflow_schedule_quota_skips' | 'workflow_pending_age_seconds' | 'workflow_waiting_age_seconds' | 'workflow_due_age_seconds' | 'custom_metric' | 'log_search_matches' | 'queue_backlog' | 'queue_oldest_age_seconds' | 'log_error_lines' | 'log_warn_lines' | 'slo_budget_burn' | 'slo_budget_remaining_pct' | 'synthetic_check_consecutive_failures' | 'synthetic_check_latency_p95_ms' | 'edge_rule_hits' | 'edge_rule_log_hits' | 'edge_rule_activity' | 'cache_refresh_wakes' | 'route_insights_detected' | 'route_monitor_incidents' | 'route_health_holds' | 'ai_budget_alerts' | 'negative_margin_customers' | 'oom_kills' | 'boot_failures' | 'job_failures' | 'cron_missed_runs' | 'agent_run_failures' | 'agent_missed_runs' | 'agent_run_loops' | 'agent_run_spend_usd' | 'agent_run_score_avg' | 'agent_trace_failures' | 'agent_trace_loops' | 'agent_trace_cost_usd' | 'agent_trace_score_avg' | 'cache_memory_used_pct' | 'cache_evicted_keys' | 'cache_resets';
  comparison: 'gt' | 'gte' | 'lt' | 'lte' | 'above_baseline' | 'below_baseline';
  threshold: number;
  window_spec: '5m' | '15m' | '1h' | '6h' | '24h' | '7d' | '15d';
  /**
   * Source dimension for failed_invocations; omit when metric is not failed_invocations (xor_chk).
   */
  failure_source?: 'any' | 'cron' | 'queue' | 'delayed_task' | 'async_invoke' | 'inbound_webhook';
  /**
   * The pushed custom metric a custom_metric rule watches. Present only when metric is custom_metric.
   */
  custom_metric_name?: string;
  /**
   * The labelled series a custom_metric rule watches: the series with exactly these labels. Absent when the rule watches the aggregate.
   */
  custom_metric_labels?: Record<string, string>;
  /**
   * The canonical log search filters a log_search_matches rule counts. Present only when metric is log_search_matches.
   */
  log_query?: string;
  /**
   * The job a job_failures rule counts; absent when it counts every job of the account.
   */
  job_name?: string;
  /**
   * The cron a cron_missed_runs rule, or a failed_invocations rule with failure_source cron, watches; absent when it watches every cron of the app.
   */
  cron_id?: string;
  /**
   * The agent an agent_run_failures, agent_missed_runs, agent_run_loops, agent_run_spend_usd or agent_run_score_avg rule watches, or the outside agent of an agent_trace_* rule; absent when it watches every agent the rule may see.
   */
  agent_name?: string;
  /**
   * The score an agent_run_score_avg or agent_trace_score_avg rule averages; absent when it averages every score.
   */
  agent_score_name?: string;
  /**
   * The customer SLO an slo_budget_burn or slo_budget_remaining_pct rule watches; absent for other metrics.
   */
  slo_id?: string;
  /**
   * The synthetic check a synthetic_check_* rule watches; absent for other metrics.
   */
  synthetic_check_id?: string;
  /**
   * Signed webhook destination; empty for a rule that delivers only to notification channels.
   */
  webhook_url: string;
  /**
   * Notification channels the rule delivers fires and resolves to.
   */
  channel_ids?: Array<string>;
  /**
   * Literal "***" — the plaintext is never returned.
   */
  webhook_secret_sealed_masked: string;
  cooldown_minutes: number;
  /**
   * What to do when the rule fires. webhook = fire the configured webhook only (legacy default). rollback = roll the rule's app back to its last live deployment. demote = pin the current canary step (no traffic advance). promote = short-circuit the canary ladder to 100%. Pre-auth target and MCP task, event consumer, and workflow metrics support webhook only.
   */
  action: 'webhook' | 'rollback' | 'demote' | 'promote';
  /**
   * Evaluation state. degraded means the rule's own metric source is unavailable; unknown means insufficient samples, compacted event history, or a paused event consumer.
   */
  state: 'ok' | 'firing' | 'degraded' | 'unknown';
  last_fired_at?: string;
  last_evaluated_at?: string;
  anomaly_evaluation?: AlertAnomalyEvaluation;
  created_at: string;
  updated_at: string;
};

