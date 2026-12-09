/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresBackupVerification } from './ManagedPostgresBackupVerification.js';
import type { ManagedPostgresRecoveryAction } from './ManagedPostgresRecoveryAction.js';
/**
 * Recorded portable backup delivery and verification evidence for databases with a schedule or retained verification history. Included when native PostgreSQL operations are enabled.
 */
export type ManagedPostgresRecoveryBackup = {
  state: 'no_delivery' | 'delivered_unverified' | 'delivery_unverifiable' | 'verification_running' | 'verification_failed' | 'cleanup_pending' | 'verified';
  last_delivered_at?: string;
  latest_archive_id?: string;
  /**
   * Automatic verification is enabled for new deliveries.
   */
  verify_after_delivery?: boolean;
  /**
   * The latest delivery is queued for automatic verification.
   */
  verification_pending?: boolean;
  /**
   * Why the queued delivery is waiting.
   */
  verification_blocker?: 'previous_verification_active';
  /**
   * Whether a passing receipt covers the current delivery.
   */
  verified_latest: boolean;
  latest_run?: ManagedPostgresBackupVerification;
  failed_run?: ManagedPostgresBackupVerification;
  last_passed?: ManagedPostgresBackupVerification;
  action?: ManagedPostgresRecoveryAction;
};

