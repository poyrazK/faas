/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Latest recorded provider lineage verification for a visible restore of the selected source's current data resource. Included in single-database reads. A verified result describes provider lineage. SQL checks are performed separately.
 */
export type ManagedPostgresRestoreVerification = {
  status: 'verified' | 'no_evidence' | 'unknown';
  /**
   * Stable reason for the restore verification status.
   */
  code: string;
  /**
   * Explanation of the restore verification status.
   */
  detail: string;
  /**
   * Restore point of the verified copy.
   */
  point_in_time?: string;
  /**
   * When provider lineage verification was first recorded.
   */
  verified_at?: string;
  /**
   * Gregale ID of the verified copy.
   */
  target_database_id?: string;
  /**
   * Current lifecycle state of the verified copy.
   */
  target_state?: 'provisioning' | 'ready' | 'updating' | 'deleting' | 'failed' | 'deleted';
};

