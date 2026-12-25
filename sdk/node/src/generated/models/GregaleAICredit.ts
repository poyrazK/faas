/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AIModelCreditEntry } from './AIModelCreditEntry.js';
/**
 * AI allowance, credit, packs on sale and the newest credit changes.
 */
export type GregaleAICredit = {
  /**
   * Prepaid credit left on the account; a refund of spent credit makes it negative.
   */
  credit_millicents: number;
  /**
   * The allowance of the current UTC month under the account plan.
   */
  allowance_millicents: number;
  allowance_used_millicents: number;
  /**
   * Allowance and credit left together.
   */
  available_millicents: number;
  allowance_resets_at: string;
  /**
   * Credit packs on sale, in US cents.
   */
  pack_cents: Array<number>;
  entries: Array<AIModelCreditEntry>;
};

