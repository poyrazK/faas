/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresPromotionQueryImpact } from './PostgresPromotionQueryImpact.js';
import type { PostgresPromotionQueryNotification } from './PostgresPromotionQueryNotification.js';
/**
 * Historical database-wide query evidence saved for one exact promotion. Available with account-wide PostgreSQL read access until expires_at.
 */
export type PostgresPromotionQueryCapture = {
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
  result?: PostgresPromotionQueryImpact;
};

