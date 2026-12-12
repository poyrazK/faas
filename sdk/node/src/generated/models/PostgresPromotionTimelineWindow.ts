/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The bounds and observation coverage for a promotion timeline interval.
 */
export type PostgresPromotionTimelineWindow = {
  start: string;
  end: string;
  coverage_percent?: number;
  observed_boots?: number;
  observed_through?: string;
  boot_at?: string;
};

