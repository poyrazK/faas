/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The lowest Gregale plan that lifts a plan-limit refusal, and its price. Omitted when no plan lifts it.
 */
export type PlanUpgrade = {
  /**
   * The plan to move to.
   */
  plan: 'hobby' | 'pro' | 'scale';
  /**
   * The plan's monthly list price in cents, before tax.
   */
  monthly_price_cents: number;
  /**
   * The currency of the price.
   */
  currency: 'usd';
  /**
   * The slug of the organization whose plan refused the request. Omitted for your personal account's plan.
   */
  organization?: string;
};

