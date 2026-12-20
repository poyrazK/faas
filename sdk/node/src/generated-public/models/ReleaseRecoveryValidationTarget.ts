/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Release recovery validation target.
 */
export type ReleaseRecoveryValidationTarget = {
  /**
   * Target reduction in basis points. 500 means five percentage points.
   */
  drop_off_reduction_bps: number;
  /**
   * Minimum accounts reaching the measured step in each comparison period.
   */
  min_accounts: number;
};

