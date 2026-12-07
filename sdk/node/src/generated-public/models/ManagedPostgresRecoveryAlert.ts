/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRecoveryAction } from './ManagedPostgresRecoveryAction.js';
/**
 * A recorded recovery alert with its evidence, notification state and follow-up.
 */
export type ManagedPostgresRecoveryAlert = {
  alert_id: string;
  condition: 'failed' | 'stale' | 'blocked' | 'backup_failed' | 'backup_overdue' | 'backup_cleanup_stalled';
  code: string;
  next_action: string;
  run_id?: string;
  /**
   * Archive associated with a portable backup alert.
   */
  archive_id?: string;
  action?: ManagedPostgresRecoveryAction;
  last_success_at?: string;
  opened_at: string;
  resolved_at?: string;
  resolution?: 'verified' | 'condition_cleared' | 'source_changed' | 'monitoring_disabled';
  email_status: 'pending' | 'sent' | 'skipped' | 'failed';
};

