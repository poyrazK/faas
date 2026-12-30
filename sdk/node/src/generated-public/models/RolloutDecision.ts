/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EventLossPromotionReport } from './EventLossPromotionReport.js';
import type { ReleaseGateResult } from './ReleaseGateResult.js';
import type { RolloutDecisionSample } from './RolloutDecisionSample.js';
import type { RolloutDecisionSignals } from './RolloutDecisionSignals.js';
/**
 * Evidence behind one decision about a rollout: why a canary stage advanced, is held, or was aborted. Worker decisions contain aggregates. Control-plane decisions can also include retained-event evidence.
 */
export type RolloutDecision = {
  kind: 'advance' | 'hold' | 'abort';
  /**
   * Closed set; the breaker rules reuse the canary_progression_circuit_breaker_total event names.
   */
  rule: 'advance_healthy' | 'advance_probe_evidence' | 'advance_low_traffic' | 'advance_no_predecessor' | 'advance_manual' | 'advance_event_loss' | 'hold_insufficient_samples' | 'hold_signal_unavailable' | 'hold_observation_unavailable' | 'hold_health_alert' | 'abort_5xx' | 'abort_p95_latency' | 'abort_cold_boot_p95' | 'abort_cpu_per_request' | 'abort_dependency_errors' | 'abort_oom' | 'abort_crash_loop' | 'abort_manual' | 'abort_worker_lease_expired' | 'abort_post_release_5xx' | 'abort_post_release_p95_latency' | 'abort_release_gate' | 'abort_post_release_gate' | 'hold_awaiting_approval' | 'hold_event_loss' | 'abort_event_loss_timeout' | 'abort_approval_rejected' | 'abort_approval_timeout' | 'abort_route_health_timeout' | 'hold_visual_check' | 'abort_visual_check_timeout';
  /**
   * The circuit breaker's aggregate-only reason.
   */
  summary?: string;
  /**
   * Zero-based canary step that was evaluated.
   */
  step: number;
  /**
   * The candidate's share during the observation window.
   */
  traffic_percent: number;
  window_start?: string;
  window_end?: string;
  stable_deployment_id?: string;
  candidate?: RolloutDecisionSample;
  stable?: RolloutDecisionSample;
  /**
   * The 5xx sample included synthetic probes of the app.
   */
  probes_included?: boolean;
  signals?: RolloutDecisionSignals;
  /**
   * The release gates judged with this decision.
   */
  gates?: Array<ReleaseGateResult>;
  /**
   * The retained-event report recorded by the control plane at final canary cutover.
   */
  event_loss_promotion?: EventLossPromotionReport;
  /**
   * Post-release decisions only: why an automatic rollback did not take the release off: the problem code that refused it, such as rollback_crosses_release, or rollback_failed when it ran and did not restore the previous release. The regression was found; the release keeps serving until someone rolls back or ships a fix.
   */
  rollback_skipped?: string;
  decided_at: string;
};

