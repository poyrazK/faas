/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EmailStanding } from './EmailStanding.js';
/**
 * The account's email use this UTC month against its plan.
 */
export type EmailUsage = {
  plan: string;
  /**
   * Emails the plan includes each UTC month.
   */
  allowance: number;
  month: number;
  today: number;
  pending: number;
  /**
   * Today's send cap: a new sender's ramp, or the account daily limit.
   */
  daily_limit: number;
  standing: EmailStanding;
};

