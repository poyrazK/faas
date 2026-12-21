/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Save release recovery retention snapshot request.
 */
export type SaveReleaseRecoveryRetentionSnapshotRequest = {
  /**
   * Evaluation cutoff from the latest live comparison.
   */
  as_of: string;
  /**
   * Fingerprint from the completed live comparison.
   */
  save_hash: string;
};

