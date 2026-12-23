/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseRecoveryOverlapAccount } from './ReleaseRecoveryOverlapAccount.js';
import type { ReleaseRecoveryRetentionEvidence } from './ReleaseRecoveryRetentionEvidence.js';
/**
 * Release recovery validation retention.
 */
export type ReleaseRecoveryValidationRetention = (ReleaseRecoveryRetentionEvidence & {
  /**
   * A page of overlapping accounts in customer ID order.
   */
  overlap_accounts: Array<ReleaseRecoveryOverlapAccount>;
  /**
   * Cursor for the next page when more overlapping accounts exist.
   */
  next_overlap_cursor?: string;
  /**
   * Present when the aggregate can be saved.
   */
  save_hash?: string;
  /**
   * Capture time when this segment and duration already have a saved comparison.
   */
  captured_at?: string;
  /**
   * The existing snapshot used different baseline entry dates from the live comparison.
   */
  saved_baseline_differs?: boolean;
});

