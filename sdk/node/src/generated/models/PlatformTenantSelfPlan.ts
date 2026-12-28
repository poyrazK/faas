/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { APIConsumerRateCardTier } from './APIConsumerRateCardTier.js';
import type { PlatformTenantPlanBudget } from './PlatformTenantPlanBudget.js';
/**
 * A plan as its tenant sees it.
 */
export type PlatformTenantSelfPlan = {
  id: string;
  name: string;
  /**
   * Higher is bigger; absent on a plan the owner did not offer.
   */
  self_serve_rank?: number;
  currency: string;
  unit: string;
  price_millicents_per_unit: number;
  included_units_per_month: number;
  tiers?: Array<APIConsumerRateCardTier>;
  tier_mode: 'graduated' | 'volume';
  base_fee_millicents_per_month?: number;
  minimum_millicents_per_month?: number;
  prorate_monthly_fees?: boolean;
  request_budget?: PlatformTenantPlanBudget;
  ai_customer_daily_token_limit?: number;
  ai_customer_daily_cost_limit_millicents?: number;
  /**
   * What the plan includes; null when it includes everything.
   */
  features?: any[] | null;
};

