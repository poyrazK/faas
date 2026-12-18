/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The retained receiver and regression thresholds for PostgreSQL promotion alerts.
 */
export type PostgresPromotionQueryAlertPolicy = {
  webhook_id: string;
  min_latency_increase_percent: number;
  min_added_execution_ms_per_minute: number;
};

