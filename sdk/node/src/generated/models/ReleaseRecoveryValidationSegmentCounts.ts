/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Release recovery validation segment counts.
 */
export type ReleaseRecoveryValidationSegmentCounts = {
  /**
   * Accounts that reached the measured step in this segment.
   */
  reached_step: number;
  /**
   * Accounts whose next event matched the original drop-off path.
   */
  hit_path: number;
};

