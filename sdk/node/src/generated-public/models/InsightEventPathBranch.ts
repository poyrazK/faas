/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Insight event path branch.
 */
export type InsightEventPathBranch = {
  event: string;
  accounts: number;
  /**
   * Accounts whose complete window had no event after this prefix within the displayed depth.
   */
  stopped_accounts: number;
  /**
   * Accounts following the less common next events grouped below the five displayed branches.
   */
  other_accounts: number;
  children?: Array<InsightEventPathBranch>;
};

