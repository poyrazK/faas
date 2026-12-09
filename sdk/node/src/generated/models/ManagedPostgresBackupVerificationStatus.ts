/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresBackupVerification } from './ManagedPostgresBackupVerification.js';
/**
 * The latest delivery, current verification and last passing archive receipt.
 */
export type ManagedPostgresBackupVerificationStatus = {
  database_id: string;
  latest_archive_id?: string;
  last_delivered_at?: string;
  /**
   * Whether the current delivery can be pinned by manifest checksum.
   */
  delivery_verifiable: boolean;
  latest_run?: ManagedPostgresBackupVerification;
  last_passed?: ManagedPostgresBackupVerification;
  /**
   * Whether the schedule automatically verifies each new delivery.
   */
  verify_after_delivery?: boolean;
  /**
   * Whether the most recent delivery is queued before a verification run starts.
   */
  verification_pending?: boolean;
  /**
   * Reason verification of this schedule's latest archive is still queued.
   */
  verification_blocker?: 'previous_verification_active';
  /**
   * Whether a passing receipt matches the latest delivery.
   */
  verified_latest: boolean;
};

