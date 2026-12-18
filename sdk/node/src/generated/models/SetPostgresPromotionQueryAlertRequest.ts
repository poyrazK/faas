/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Select a regression receiver and the thresholds that qualify a query alert.
 */
export type SetPostgresPromotionQueryAlertRequest = {
  /**
   * An enabled JSON or CloudEvents webhook UUID on the binding app, or an empty string to disable notifications.
   */
  webhook_id: string;
  /**
   * Defaults to 30 when opting in.
   */
  min_latency_increase_percent?: number;
  /**
   * Defaults to 1000 when opting in.
   */
  min_added_execution_ms_per_minute?: number;
};

