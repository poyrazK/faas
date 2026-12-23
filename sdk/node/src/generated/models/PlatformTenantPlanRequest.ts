/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { APIConsumerRateCardTier } from './APIConsumerRateCardTier.js';
import type { PlatformTenantPlanBudget } from './PlatformTenantPlanBudget.js';
/**
 * A reusable tenant plan: rate card terms and an optional request budget that assigning the plan applies.
 */
export type PlatformTenantPlanRequest = {
  name: string;
  currency: string;
  price_millicents_per_unit: number;
  included_units_per_month?: number;
  tiers?: Array<APIConsumerRateCardTier>;
  route_weights?: Record<string, number>;
  request_budget?: PlatformTenantPlanBudget;
  /**
   * What the card a plan assignment creates prices. Assigning a plan also starts a free card for each other unit the tenant is charged for, so the plan is the tenant's whole price.
   */
  unit?: string;
  /**
   * Fixed monthly charge per tenant the plan's card sets.
   */
  base_fee_millicents_per_month?: number;
  /**
   * Minimum monthly usage charge per tenant the plan's card sets.
   */
  minimum_millicents_per_month?: number;
  /**
   * Prorate the first month's fees.
   */
  prorate_monthly_fees?: boolean;
  /**
   * How the plan's ladder prices a tenant's month; volume needs tiers.
   */
  tier_mode?: 'graduated' | 'volume';
  /**
   * AI tokens each customer on the plan may use per UTC day in every AI integration of the account. Applies at once to customers on the plan; a customer's own limit on an integration wins. On update, null clears it and a missing key keeps it.
   */
  ai_customer_daily_token_limit?: number | null;
  /**
   * AI cost in USD millicents each customer on the plan may use per UTC day in every AI integration of the account. Same rules as ai_customer_daily_token_limit.
   */
  ai_customer_daily_cost_limit_millicents?: number | null;
  /**
   * AI gateway markup the rate card an assignment creates bills (USD request plans only). On update, null clears it and a missing key keeps it.
   */
  ai_markup_basis_points?: number | null;
  /**
   * Offers the plan to tenants, who may pick it themselves; a higher rank is a bigger plan. Unique per account. A plan with a monthly fee or minimum needs prorate_monthly_fees. On update, null clears it and a missing key keeps it.
   */
  self_serve_rank?: number | null;
  /**
   * Feature keys the plan includes. Null does not restrict features; an empty list includes none. Applies at once to customers on the plan. On update, null clears the list and a missing key keeps it.
   */
  features?: any[] | null;
};

