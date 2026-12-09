/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresPromotionCaptureReadiness } from './PostgresPromotionCaptureReadiness.js';
import type { PostgresPromotionQueryAlertPolicy } from './PostgresPromotionQueryAlertPolicy.js';
/**
 * The selected binding for post-promotion query sampling and any saved alert settings.
 */
export type PostgresPromotionQueryCapturePolicy = {
  environment_id: string;
  binding_id?: string;
  database_id?: string;
  app_id?: string;
  enabled_at?: string;
  regression_alert?: PostgresPromotionQueryAlertPolicy;
  readiness?: PostgresPromotionCaptureReadiness;
};

