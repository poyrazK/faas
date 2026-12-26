/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresPromotionCaptureTimeline } from './PostgresPromotionCaptureTimeline.js';
import type { PostgresPromotionQueryIncidentCall } from './PostgresPromotionQueryIncidentCall.js';
import type { PostgresPromotionQueryNotification } from './PostgresPromotionQueryNotification.js';
/**
 * Recorded PostgreSQL capture and delivery evidence for one promotion. Present when PostgreSQL history is requested.
 */
export type PostgresPromotionCaptureHistoryItem = {
  status: 'not_recorded' | 'skipped' | 'pending' | 'captured' | 'insufficient_evidence' | 'expired' | 'unavailable';
  code: string;
  /**
   * Outcome from the retained comparison, independent of notification thresholds.
   */
  comparison_outcome?: 'slower_queries' | 'no_slower_queries' | 'insufficient_evidence';
  database_id?: string;
  decided_at?: string;
  retry_at?: string;
  captured_at?: string;
  expires_at?: string;
  regression_notification?: PostgresPromotionQueryNotification;
  follow_up?: PostgresPromotionQueryIncidentCall;
  saved_timeline?: PostgresPromotionCaptureTimeline;
};

