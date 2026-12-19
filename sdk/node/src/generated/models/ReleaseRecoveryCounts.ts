/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Release recovery counts.
 */
export type ReleaseRecoveryCounts = {
  /**
   * Fixed cohort members who completed the missed event in the observed window.
   */
  recovered: number;
  /**
   * Available members with no matching event in the observed window.
   */
  remaining: number;
  /**
   * Members removed since capture.
   */
  unavailable: number;
};

