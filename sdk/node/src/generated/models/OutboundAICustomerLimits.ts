/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { OutboundAICustomerLimit } from './OutboundAICustomerLimit.js';
/**
 * An integration's per-customer AI limits by customer name, with the defaults they replace.
 */
export type OutboundAICustomerLimits = {
  /**
   * The integration's token limit for customers without their own; null when unlimited.
   */
  customer_daily_token_limit: number | null;
  /**
   * The integration's cost limit for customers without their own; null when unlimited.
   */
  customer_daily_cost_limit_millicents: number | null;
  limits: Array<OutboundAICustomerLimit>;
};

