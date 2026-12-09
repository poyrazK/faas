/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresBackupVerification } from './ManagedPostgresBackupVerification.js';
import type { ManagedPostgresRecoveryAction } from './ManagedPostgresRecoveryAction.js';
/**
 * Recorded portable backup freshness evidence for the latest delivery.
 */
export type ManagedPostgresBackupCheck = {
  database_id: string;
  passed: boolean;
  status: 'passed' | 'missing' | 'unverified' | 'pending' | 'cleanup_pending' | 'failed' | 'unavailable' | 'stale';
  /**
   * Stable reason for the verdict.
   */
  code: string;
  detail: string;
  evaluated_at: string;
  max_age_seconds: number;
  latest_archive_id?: string;
  last_delivered_at?: string;
  /**
   * Original capture time from the passing receipt for this delivery.
   */
  captured_at?: string;
  /**
   * SQL check time from that receipt.
   */
  checked_at?: string;
  archive_age_seconds?: number;
  latest_run?: ManagedPostgresBackupVerification;
  last_passed?: ManagedPostgresBackupVerification;
  action?: ManagedPostgresRecoveryAction;
};

