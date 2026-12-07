/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A review of the schedule and destination that an on-demand backup would use.
 */
export type ManagedPostgresBackupRefreshPlan = {
  database_id: string;
  bucket_app_id: string;
  bucket_id: string;
  daily_at_utc: string;
  next_run_at: string;
  plan_digest: string;
  promotion_readiness_notice?: string;
};

