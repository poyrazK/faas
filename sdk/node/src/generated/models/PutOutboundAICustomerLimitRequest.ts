/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One customer's own UTC-day AI limits; at least one is required, and a null one keeps the integration's.
 */
export type PutOutboundAICustomerLimitRequest = {
  daily_token_limit?: number | null;
  daily_cost_limit_millicents?: number | null;
};

