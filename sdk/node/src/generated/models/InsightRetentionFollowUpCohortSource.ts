/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightStepRequest } from './InsightStepRequest.js';
/**
 * Insight retention follow up cohort source.
 */
export type InsightRetentionFollowUpCohortSource = {
  report_key: string;
  report_name: string;
  alert_id: string;
  alert_at: string;
  segment_index: number;
  segment_property: string;
  segment_kind: 'value' | 'missing' | 'other';
  segment_value?: string;
  return_step: InsightStepRequest;
  follow_up_days: number;
  /**
   * Optional return rate target fixed when the cohort is saved. One basis point is 0.01 percentage points.
   */
  target_return_rate_bps?: number;
  /**
   * Whether the follow-up sends a notification to the source alert's channels if its target is missed.
   */
  notify_if_target_missed?: boolean;
};

