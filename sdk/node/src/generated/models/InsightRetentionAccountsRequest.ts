/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightRetentionRequest } from './InsightRetentionRequest.js';
/**
 * Insight retention accounts request.
 */
export type InsightRetentionAccountsRequest = {
  retention: InsightRetentionRequest;
  /**
   * Optional cutoff for completed return periods from the report.
   */
  as_of?: string;
  /**
   * One-based return period.
   */
  period: number;
  /**
   * UTC cohort start. Select either a cohort or a breakdown.
   */
  cohort_start?: string;
  /**
   * Value from the retention report's breakdown row.
   */
  breakdown?: string;
  outcome: 'returned' | 'missed';
  /**
   * Membership timestamp of the single live cohort selected for this cell.
   */
  cohort_refreshed_at?: string;
  /**
   * The next cursor from the preceding page of the same query.
   */
  after?: string;
};

