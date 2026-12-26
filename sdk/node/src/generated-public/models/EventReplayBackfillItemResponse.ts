/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EventRecoveryExecution } from './EventRecoveryExecution.js';
/**
 * Metadata-only outcome for one envelope included in a durable backfill.
 */
export type EventReplayBackfillItemResponse = {
  /**
   * Exact invocation admitted by this release backfill.
   */
  invocation_id?: string;
  /**
   * Generation captured at admission.
   */
  replay_generation?: number;
  execution?: EventRecoveryExecution;
  event_source: string;
  event_id: string;
  event_type: string;
  schema_version?: string;
  accepted_at: string;
  state: 'pending' | 'processing' | 'enqueued' | 'filtered' | 'failed' | 'skipped_captured' | 'skipped_unknown' | 'skipped_existing' | 'skipped_unsettled' | 'cancelled';
  attempts: number;
  failure_code?: string;
  /**
   * Routing diagnostic clipped to at most 1024 UTF-8 bytes.
   */
  last_error?: string;
  /**
   * Whether the failure code or routing diagnostic was clipped.
   */
  details_truncated?: boolean;
  retryable: boolean;
  updated_at: string;
  /**
   * Account-authenticated receipt inspection; omitted after the original receipt expires.
   */
  receipt_url?: string;
  /**
   * Handler attempt history for this consumer; omitted when retained delivery provenance or current app ownership is unavailable.
   */
  attempt_history_url?: string;
  /**
   * Retained workflow run admitted for this item, when still present.
   */
  workflow_run_id?: string;
  /**
   * Current state of the retained workflow run, when still present.
   */
  workflow_run_status?: string;
};

