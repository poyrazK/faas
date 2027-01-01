/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresPromotionQueryNotification } from './PostgresPromotionQueryNotification.js';
/**
 * Identity, observation times and notification state for the retained promotion capture.
 */
export type PostgresPromotionQueryCaptureMetadata = {
  promotion_id: string;
  environment_id: string;
  database_id: string;
  app_id: string;
  previous_release_id: string;
  target_release_id: string;
  status: 'pending' | 'captured' | 'insufficient_evidence';
  ready_at: string;
  captured_at?: string;
  expires_at: string;
  regression_notification?: PostgresPromotionQueryNotification;
};

