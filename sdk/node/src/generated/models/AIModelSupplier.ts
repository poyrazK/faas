/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A host whose models Gregale resells.
 */
export type AIModelSupplier = {
  id: string;
  name: string;
  origin: string;
  key_configured: boolean;
  /**
   * Reference to the written resale approval.
   */
  resale_approval: string;
  daily_cost_limit_millicents: number;
  spent_today_millicents: number;
  enabled: boolean;
  updated_at: string;
};

