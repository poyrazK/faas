/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Insight retention account.
 */
export type InsightRetentionAccount = {
  customer_id: string;
  name?: string;
  external_ref?: string;
  first_at: string;
  /**
   * Inclusive start of this account's return period.
   */
  period_from: string;
  /**
   * Exclusive end of this account's return period.
   */
  period_until: string;
  /**
   * Earliest qualifying return in the completed period.
   */
  return_at?: string;
};

