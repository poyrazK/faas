/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The duration and sampling coverage used to normalize observed query metrics.
 */
export type PostgresQueryComparisonWindow = {
  database_id: string;
  enabled: boolean;
  since: string;
  last_sample_at?: string;
  observed_through?: string;
  until?: string;
  observed_boots?: number;
  observed_seconds: number;
  coverage_percent: number;
  boot_at?: string;
};

