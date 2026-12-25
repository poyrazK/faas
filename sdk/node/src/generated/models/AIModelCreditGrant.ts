/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AIModelBalance } from './AIModelBalance.js';
/**
 * The balance after a credit grant.
 */
export type AIModelCreditGrant = (AIModelBalance & {
  /**
   * This Idempotency-Key granted the credit before; nothing was added.
   */
  already_granted: boolean;
});

