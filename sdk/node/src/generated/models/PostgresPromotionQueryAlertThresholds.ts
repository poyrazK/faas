/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The latency and execution-time thresholds used to detect a query regression.
 */
export type PostgresPromotionQueryAlertThresholds = {
  min_latency_increase_percent: number;
  min_added_execution_ms_per_minute: number;
};

