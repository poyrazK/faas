/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventLossRollback } from './ReleaseEventLossRollback.js';
import type { ReleaseEventRecoveryReceipt } from './ReleaseEventRecoveryReceipt.js';
/**
 * Confirmed outcomes for original event deliveries after a production cutover.
 */
export type ReleaseEventExecutionWatch = {
  deployment_id: string;
  predecessor_deployment_id?: string;
  /**
   * Optional action for breaches of the terminal failure budget.
   */
  on_breach?: 'alert' | 'rollback';
  /**
   * Distinct receipts with terminal failures allowed before checked rollback.
   */
  max_terminal_failed_events?: number;
  rollback?: ReleaseEventLossRollback;
  status: 'observing' | 'passed' | 'exceeded' | 'inconclusive';
  reason: 'collecting' | 'failure_budget_exceeded' | 'terminal_failure_budget_exceeded' | 'incomplete_evidence' | 'release_replaced' | 'insufficient_events' | 'within_budget';
  started_at: string;
  deadline_at: string;
  observed_at?: string;
  finished_at?: string;
  alerted_at?: string;
  min_events: number;
  max_failed_events: number;
  /**
   * Distinct receipts with a confirmed success or handler failure on this deployment.
   */
  confirmed_events: number;
  /**
   * Distinct receipts with at least one confirmed failed attempt on this deployment.
   */
  failed_events: number;
  /**
   * Distinct receipts with a confirmed success, terminal failure or dead letter on this deployment.
   */
  confirmed_terminal_events: number;
  /**
   * Distinct receipts with a confirmed terminal failure or dead letter on this deployment.
   */
  terminal_failed_events: number;
  succeeded: number;
  retried: number;
  failed: number;
  dead_lettered: number;
  pending: number;
  unknown: number;
  truncated: boolean;
  examples: Array<ReleaseEventRecoveryReceipt>;
};

