/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { BackupSchedulePendingFollowUp } from './BackupSchedulePendingFollowUp.js';
/**
 * Recorded phase timing and next read for a pending reviewed first backup.
 */
export type BackupSchedulePendingDiagnostics = {
  /**
   * Recorded blocker or progress. Evidence unavailable means the current source does not establish a more specific explanation.
   */
  reason_code: 'evidence_unavailable' | 'scheduled_start_pending' | 'schedule_retry_backoff' | 'export_queued' | 'export_running' | 'archive_ready_for_delivery' | 'verification_admission_pending' | 'verification_slot_occupied' | 'verification_retry_backoff' | 'verification_queued' | 'verification_restoring' | 'verification_checking' | 'verification_cleaning_up';
  observed_at: string;
  /**
   * Recorded start of the current first-run phase, when available.
   */
  phase_since?: string;
  /**
   * Whole seconds from phase_since to observed_at.
   */
  phase_age_seconds?: number;
  last_progress_at?: string;
  last_progress_code?: 'plan_applied' | 'delivery_started' | 'export_created' | 'archive_delivered' | 'verification_admitted' | 'sql_checked' | 'cleanup_started';
  /**
   * Recorded retry time of the matching delivery or verification.
   */
  next_retry_at?: string;
  follow_up: BackupSchedulePendingFollowUp;
};

