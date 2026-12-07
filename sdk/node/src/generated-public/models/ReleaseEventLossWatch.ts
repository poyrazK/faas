/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventLossRollback } from './ReleaseEventLossRollback.js';
import type { ReleaseEventRecoveryReceipt } from './ReleaseEventRecoveryReceipt.js';
/**
 * Observed event routing losses after production cutover.
 */
export type ReleaseEventLossWatch = {
  deployment_id: string;
  predecessor_deployment_id?: string;
  status: 'observing' | 'passed' | 'exceeded' | 'inconclusive';
  reason: 'collecting' | 'budget_exceeded' | 'incomplete_evidence' | 'no_predecessor' | 'window_ended_early' | 'insufficient_sample' | 'within_budget';
  started_at: string;
  deadline_at: string;
  observed_at?: string;
  finished_at?: string;
  alerted_at?: string;
  min_events: number;
  max_event_loss: number;
  examined_count: number;
  /**
   * Confirmed receipts that would have matched the predecessor.
   */
  matched_count: number;
  lost_event_count: number;
  unknown_count: number;
  /**
   * Evidence has missing or unverified receipts.
   */
  incomplete: boolean;
  examples: Array<ReleaseEventRecoveryReceipt>;
  /**
   * Recovery preview after the exact predecessor has been restored and is still active.
   */
  recovery_url?: string;
  /**
   * Optional automatic rollback action. Omission uses alerting.
   */
  on_breach?: 'alert' | 'rollback';
  rollback?: ReleaseEventLossRollback;
};

