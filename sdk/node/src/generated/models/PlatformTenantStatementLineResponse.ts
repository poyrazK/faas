/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Compact immutable invoice line grouped by app, tenant-attributed consumer, surface, or JWT rule, and effective price source. window_start is the earliest included UTC minute; window_end is the exclusive end after the latest included minute and may span gaps. Exact minute coverage remains internal for additive revisions. Exactly one of consumer_id, surface_id, or jwt_authorization_rule_id is present. Each line is billable_units × price_millicents_per_unit; free allowance units and each ladder step have their own line. In an adjustment that re-prices a month for a tenant allowance or tiers, a line is the difference from finalized revisions and can be negative, while the revision total never is. An AI line instead carries ai_integration_id; its billable_units are AI gateway tokens and its amount is their provider cost with the tenant card's markup, at price 0. A line of hosted agent runs carries agent_id and agent_offer_revision instead; its billable_units are runs at the offer's price, or usage-priced runs at price 0 whose amount is their total.
 */
export type PlatformTenantStatementLineResponse = {
  /**
   * Absent on an agent run line, and on an AI line for a caller outside Gregale.
   */
  app_id?: string;
  consumer_id?: string;
  surface_id?: string;
  jwt_authorization_rule_id?: string;
  /**
   * The AI gateway integration of an AI line; never beside consumer_id, surface_id or jwt_authorization_rule_id.
   */
  ai_integration_id?: string;
  /**
   * The hosted agent of an agent run line, which has no app, consumer, surface or rate card.
   */
  agent_id?: string;
  /**
   * The revision of the agent's offer that priced the runs; present with agent_id.
   */
  agent_offer_revision?: number;
  window_start: string;
  /**
   * Exclusive end after the latest included UTC minute; gaps inside the interval may have no usage.
   */
  window_end: string;
  /**
   * Units on this line; negative only in a re-priced month adjustment.
   */
  billable_units: number;
  rate_card_id?: string;
  /**
   * Tenant-wide price source; mutually exclusive with rate_card_id.
   */
  platform_tenant_rate_card_id?: string;
  currency?: string;
  price_millicents_per_unit?: number;
  /**
   * billable_units × price_millicents_per_unit; negative only in a re-priced month adjustment.
   */
  amount_millicents: number;
};

