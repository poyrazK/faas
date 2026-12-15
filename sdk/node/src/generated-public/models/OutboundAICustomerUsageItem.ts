/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One customer's UTC-day AI usage on an integration; tokens is input plus output. external_ref and name are empty for a customer deleted since.
 */
export type OutboundAICustomerUsageItem = {
  platform_tenant_id: string;
  external_ref: string;
  name: string;
  requests: number;
  error_requests: number;
  input_tokens: number;
  output_tokens: number;
  /**
   * Part of input_tokens read from the provider's prompt cache.
   */
  cached_input_tokens: number;
  /**
   * Part of input_tokens written to the provider's prompt cache.
   */
  cache_write_tokens: number;
  tokens: number;
  cost_millicents: number;
};

