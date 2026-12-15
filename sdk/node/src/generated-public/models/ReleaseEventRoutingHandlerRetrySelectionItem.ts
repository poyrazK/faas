/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EventRecoveryExecution } from './EventRecoveryExecution.js';
import type { ReleaseEventRoutingHandlerRetryItemRecovery } from './ReleaseEventRoutingHandlerRetryItemRecovery.js';
/**
 * The scheduling and execution status of a single selected handler replay.
 */
export type ReleaseEventRoutingHandlerRetrySelectionItem = {
  /**
   * One-based position in the original routing retry batch.
   */
  position: number;
  state: 'pending' | 'waiting' | 'queued' | 'already_linked' | 'skipped';
  reason?: 'attempt_changed' | 'authorization_changed' | 'target_unavailable';
  /**
   * Last recorded reason while the item is waiting.
   */
  wait_reason?: 'delivery_capacity' | 'retry_backoff';
  /**
   * Delivery limit that blocked the item at its latest capacity check. Present when a capacity scope was recorded.
   */
  capacity_wait_scope?: 'consumer' | 'app' | 'account';
  /**
   * Start of the current continuous capacity wait. It is preserved if the blocking scope changes during the wait.
   */
  capacity_wait_started_at?: string;
  /**
   * Earliest scheduled attempt for a pending or waiting item.
   */
  next_attempt_at?: string;
  /**
   * What made the item ready for its latest attempt. Present once an attempt is recorded.
   */
  last_attempt_trigger?: 'slot_release' | 'consumer_limit_increase' | 'account_plan_upgrade' | 'scheduled_check';
  /**
   * When the worker started the latest recorded attempt.
   */
  last_attempt_at?: string;
  /**
   * Active receipt hold deadline for this pending or waiting item. Present while the exact receipt is retained and protected.
   */
  receipt_protection_until?: string;
  /**
   * Outcome used in the selection completion counts. Failed includes dead-lettered, expired, and superseded replays.
   */
  outcome?: 'in_progress' | 'succeeded' | 'failed' | 'cancelled' | 'skipped' | 'unavailable';
  /**
   * Current recovery evidence for a historical failure.
   */
  recovery?: ReleaseEventRoutingHandlerRetryItemRecovery;
  /**
   * Replay linked to the batch item when this selection processed it.
   */
  replay_invocation_id?: string;
  /**
   * Execution evidence for the exact linked replay. Saved terminal evidence survives invocation pruning.
   */
  replay_execution?: EventRecoveryExecution;
  /**
   * True when the item was skipped because an operator cancelled the selection.
   */
  cancelled_by_operator?: boolean;
};

