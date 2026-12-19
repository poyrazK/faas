/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightEventPathAccount } from './InsightEventPathAccount.js';
/**
 * Insight event path accounts page.
 */
export type InsightEventPathAccountsPage = {
  from: string;
  until: string;
  total: number;
  accounts: Array<InsightEventPathAccount>;
  next_cursor?: string;
};

