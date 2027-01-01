/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Releases that first took production traffic in a period.
 */
export type ReleaseReportPeriod = {
  releases: number;
  /**
   * Releases rolled back, or aborted after they took traffic.
   */
  failed: number;
  releases_per_week: number;
  /**
   * Absent without releases.
   */
  failure_percent?: number;
  /**
   * Median time from a failed release's first traffic until it was taken back.
   */
  recovery_seconds?: number;
};

