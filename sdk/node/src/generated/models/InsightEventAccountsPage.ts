/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightEventAccount } from './InsightEventAccount.js';
/**
 * Insight event accounts page.
 */
export type InsightEventAccountsPage = {
  from: string;
  until: string;
  /**
   * Distinct matching accounts across all pages.
   */
  total: number;
  /**
   * Total matching events across all pages.
   */
  events: number;
  accounts: Array<InsightEventAccount>;
  next_cursor?: string;
};

