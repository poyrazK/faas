/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresBackupVerification } from './ManagedPostgresBackupVerification.js';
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
   * Whether a passing receipt matches the latest delivery.
   */
  verified_latest: boolean;
};

