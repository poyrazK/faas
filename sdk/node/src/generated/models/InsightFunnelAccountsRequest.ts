/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightFunnelRequest } from './InsightFunnelRequest.js';
import type { InsightFunnelSegmentFilter } from './InsightFunnelSegmentFilter.js';
/**
 * Insight funnel accounts request.
 */
export type InsightFunnelAccountsRequest = {
  /**
   * The original funnel definition and effective time range. Set the single cohort being inspected for a cohort report. Customer units only.
   */
  funnel: InsightFunnelRequest;
  /**
   * Membership timestamp from the selected cohort in the report.
   */
  cohort_refreshed_at?: string;
  /**
   * Use the full conversion deadline for each entrant from a period comparison. Send the unchanged from and until from that period.
   */
  full_conversion_window?: boolean;
  segment?: InsightFunnelSegmentFilter;
  /**
   * One-based funnel step.
   */
  step: number;
  outcome: 'reached' | 'missing_next';
  /**
   * Sort reached accounts at step 2 or later by descending time from the preceding step. Omit to use account ID order.
   */
  sort?: 'slowest';
  /**
   * Opaque cursor from the preceding page of the same query and sort.
   */
  after?: string;
};

