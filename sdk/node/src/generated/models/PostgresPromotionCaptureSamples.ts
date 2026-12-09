/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Observed query sampling coverage used to decide whether comparisons are ready.
 */
export type PostgresPromotionCaptureSamples = {
  from: string;
  until: string;
  last_sample_at?: string;
  observed_through?: string;
  observed_seconds: number;
  observed_boots: number;
  coverage_percent: number;
};

