/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightRetentionAccount } from './InsightRetentionAccount.js';
/**
 * Insight retention accounts page.
 */
export type InsightRetentionAccountsPage = {
  from: string;
  until: string;
  /**
   * Accounts whose return period has ended.
   */
  eligible: number;
  /**
   * Eligible accounts with at least one qualifying return.
   */
  returned: number;
  accounts: Array<InsightRetentionAccount>;
  next_cursor?: string;
  /**
   * The retention query reached its unit limit.
   */
  truncated: boolean;
};

