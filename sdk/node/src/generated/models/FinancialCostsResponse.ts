/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { FinancialCostBreakdown } from './FinancialCostBreakdown.js';
import type { FinancialMeterCosts } from './FinancialMeterCosts.js';
import type { Invoice } from './Invoice.js';
/**
 * Account usage costs for a UTC period; invoice facts remain separate.
 */
export type FinancialCostsResponse = {
  account_id: string;
  currency: 'USD';
  period_start: string;
  period_end: string;
  as_of: string;
  retained_from: string;
  evidence_through_id: number;
  known_usage_millicents: number;
  meters: Array<FinancialMeterCosts>;
  scope: string;
  invoices: Array<Invoice>;
  invoice_reconciliation: 'not_reconciled';
  missing_bill_components: Array<string>;
  /**
   * The account's managed Redis cache apps among the report's applications, so a listing can show caches on their own lines. Their cost is already in the meters. Omitted when the account has none.
   */
  redis_cache_app_ids?: Array<string>;
  breakdown?: FinancialCostBreakdown;
};

