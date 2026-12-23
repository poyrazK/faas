/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightSavedAccountCohortSource } from './InsightSavedAccountCohortSource.js';
import type { RetentionFollowUpProgress } from './RetentionFollowUpProgress.js';
/**
 * Insight saved account cohort.
 */
export type InsightSavedAccountCohort = {
  id: string;
  name: string;
  source: InsightSavedAccountCohortSource;
  captured_at: string;
  /**
   * Number of accounts captured at save time.
   */
  accounts: number;
  /**
   * Saved closeout result for a finalized retention follow-up.
   */
  retention_follow_up_result?: RetentionFollowUpProgress;
  /**
   * Whether the original retention alert can still be opened. Present for retention follow-ups with a scheduled closeout.
   */
  retention_alert_available?: boolean;
};

