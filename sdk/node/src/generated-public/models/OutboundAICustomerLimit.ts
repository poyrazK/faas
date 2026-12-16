/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One customer's own UTC-day AI limits on an integration; a null limit keeps the integration's for that kind.
 */
export type OutboundAICustomerLimit = {
  platform_tenant_id: string;
  external_ref: string;
  name: string;
  daily_token_limit: number | null;
  daily_cost_limit_millicents: number | null;
  updated_at: string;
};

