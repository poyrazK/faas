/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightFunnelAccount } from './InsightFunnelAccount.js';
/**
 * Insight funnel accounts page.
 */
export type InsightFunnelAccountsPage = {
  from: string;
  until: string;
  as_of: string;
  /**
   * Matching accounts within the query's unit limit.
   */
  total: number;
  accounts: Array<InsightFunnelAccount>;
  /**
   * Opaque cursor for the next page in the requested sort order.
   */
  next_cursor?: string;
  /**
   * The funnel query reached its unit limit.
   */
  truncated: boolean;
};

