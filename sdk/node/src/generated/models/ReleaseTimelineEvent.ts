/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRoutingReceiptWatch } from './ReleaseEventRoutingReceiptWatch.js';
import type { RolloutDecision } from './RolloutDecision.js';
/**
 * One thing that happened to a release.
 */
export type ReleaseTimelineEvent = {
  at: string;
  kind: 'created' | 'scheduled' | 'schedule_started' | 'schedule_blocked' | 'schedule_cancelled' | 'approval_requested' | 'approved' | 'rejected' | 'approval_expired' | 'rollout_started' | 'advanced' | 'traffic_changed' | 'held' | 'completed' | 'aborted' | 'rollback_requested' | 'rolled_back' | 'watch_passed' | 'watch_regressed' | 'event_loss_detected' | 'event_execution_failed' | 'event_loss_rollback_blocked' | 'event_loss_rollback_failed' | 'event_execution_rollback_blocked' | 'event_execution_rollback_failed' | 'event_recovery_backfill_approved' | 'event_recovery_backfill_verified' | 'event_recovery_execution_approved' | 'event_recovery_execution_finished' | 'event_handler_check_started' | 'event_handler_check_finished' | 'event_routing_drift_detected' | 'event_routing_restored' | 'event_routing_receipt_watch_started' | 'event_routing_receipt_watch_finished' | 'superseded' | 'note';
  /**
   * What happened, in one sentence.
   */
  summary: string;
  /**
   * A person's email, or Gregale for automatic steps.
   */
  actor?: string;
  /**
   * Incident identifier for the delivery impact report.
   */
  routing_incident_id?: string;
  routing_receipt_watch?: ReleaseEventRoutingReceiptWatch;
  /**
   * The release's traffic share after this event.
   */
  traffic_percent?: number;
  /**
   * Further holds with the same rule this event stands for.
   */
  repeats?: number;
  decision?: RolloutDecision;
};

