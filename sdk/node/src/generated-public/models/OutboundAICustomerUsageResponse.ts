/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { OutboundAICustomerUsageItem } from './OutboundAICustomerUsageItem.js';
/**
 * One UTC day of per-customer AI usage, most expensive first.
 */
export type OutboundAICustomerUsageResponse = {
  usage_date: string;
  /**
   * Customers with AI usage on the day.
   */
  tracked_customers: number;
  items: Array<OutboundAICustomerUsageItem>;
};

