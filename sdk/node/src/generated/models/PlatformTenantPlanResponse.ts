/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { APIConsumerRateCardTier } from './APIConsumerRateCardTier.js';
import type { PlatformTenantPlanBudget } from './PlatformTenantPlanBudget.js';
/**
 * One tenant plan.
 */
export type PlatformTenantPlanResponse = {
  id: string;
  name: string;
  currency: string;
  price_millicents_per_unit: number;
  included_units_per_month: number;
  tiers?: Array<APIConsumerRateCardTier>;
  route_weights?: Record<string, number>;
  request_budget?: PlatformTenantPlanBudget;
  /**
   * What the plan's card prices.
   */
  unit?: string;
  base_fee_millicents_per_month?: number;
  minimum_millicents_per_month?: number;
  prorate_monthly_fees?: boolean;
  /**
   * How the plan's ladder prices a month.
   */
  tier_mode?: 'graduated' | 'volume';
  /**
   * AI tokens per customer per UTC day in every AI integration; absent when unset.
   */
  ai_customer_daily_token_limit?: number;
  /**
   * AI cost in USD millicents per customer per UTC day in every AI integration; absent when unset.
   */
  ai_customer_daily_cost_limit_millicents?: number;
  /**
   * AI markup an assignment copies into the rate card; absent when unset.
   */
  ai_markup_basis_points?: number;
  /**
   * Rank among the plans tenants may pick themselves; absent when the plan is not offered.
   */
  self_serve_rank?: number;
  /**
   * Feature keys the plan includes; null when it does not restrict features.
   */
  features?: any[] | null;
  created_at: string;
  updated_at: string;
};

