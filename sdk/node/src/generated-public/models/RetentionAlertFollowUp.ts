/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RetentionFollowUpBaseline } from './RetentionFollowUpBaseline.js';
import type { RetentionFollowUpProgress } from './RetentionFollowUpProgress.js';
/**
 * A saved follow-up cohort linked to this alert, with its result when closeout has finished.
 */
export type RetentionAlertFollowUp = {
  cohort_id: string;
  name: string;
  /**
   * Exclusive end of the follow-up window.
   */
  until: string;
  /**
   * Optional return rate target in basis points.
   */
  target_return_rate_bps?: number;
  result?: RetentionFollowUpProgress;
  /**
   * Earlier finalized follow-ups for this report with the same segment, return event and filters, and window length. Most recent first.
   */
  earlier_follow_ups?: Array<RetentionFollowUpBaseline>;
  /**
   * Later finalized follow-ups for this report with the same segment, return event and filters, and window length. Earliest first.
   */
  later_follow_ups?: Array<RetentionFollowUpBaseline>;
};

