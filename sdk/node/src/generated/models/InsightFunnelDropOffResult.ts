/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightFunnelAccountsPage } from './InsightFunnelAccountsPage.js';
import type { InsightFunnelDropOffPath } from './InsightFunnelDropOffPath.js';
/**
 * Insight funnel drop off result.
 */
export type InsightFunnelDropOffResult = {
  from: string;
  /**
   * Funnel entry range end and the observation cutoff used for drop-off paths.
   */
  until: string;
  /**
   * Accounts that missed the next step by the end of their conversion window.
   */
  total: number;
  /**
   * Accounts that had yet to reach the next step and still had time left in their conversion window.
   */
  open_windows: number;
  truncated: boolean;
  paths: Array<InsightFunnelDropOffPath>;
  account_page?: InsightFunnelAccountsPage;
};

