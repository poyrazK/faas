/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The flag configuration version and capture time recorded for a release.
 */
export type ReleaseDiffFeatureFlagEvidence = {
  /**
   * Version pinned at first traffic. Zero records a known empty bundle.
   */
  version?: number;
  captured_at?: string;
};

