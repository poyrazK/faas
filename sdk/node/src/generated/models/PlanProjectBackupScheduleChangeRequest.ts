/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The requested schedule change and approved scope for a new review.
 */
export type PlanProjectBackupScheduleChangeRequest = {
  /**
   * PostgreSQL database name or canonical UUID.
   */
  database: string;
  /**
   * Exact proposed daily UTC start in HH:MM format.
   */
  daily_at_utc: string;
  minimum_headroom_seconds?: number;
  /**
   * Optional named-consent scope. The selected scope must include every protected consumer.
   */
  environment_ids?: Array<string>;
};

