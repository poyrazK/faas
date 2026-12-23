/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightStepRequest } from './InsightStepRequest.js';
import type { RetentionAlertCohort } from './RetentionAlertCohort.js';
import type { RetentionAlertFollowUp } from './RetentionAlertFollowUp.js';
import type { RetentionAlertSegments } from './RetentionAlertSegments.js';
import type { SavedInsightAlert } from './SavedInsightAlert.js';
/**
 * Retention alert snapshot.
 */
export type RetentionAlertSnapshot = {
  id: string;
  occurred_at: string;
  transition?: 'fired';
  report_name: string;
  alert: SavedInsightAlert;
  unit: 'customer' | 'subject';
  period: 'day' | 'week';
  /**
   * The numbered retention day or week evaluated.
   */
  checkpoint: number;
  current: RetentionAlertCohort;
  previous: RetentionAlertCohort;
  /**
   * Previous retention rate minus current rate.
   */
  drop: number;
  segments?: RetentionAlertSegments;
  /**
   * Whether missed accounts were saved for the latest cohort's segments.
   */
  missed_accounts_captured?: boolean;
  return_step?: InsightStepRequest;
  follow_ups?: Array<RetentionAlertFollowUp>;
  /**
   * Whether the source retention report has channels configured for alerts.
   */
  can_notify_missed_target?: boolean;
};

