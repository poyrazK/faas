/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A supplier to store.
 */
export type PutAIModelSupplierRequest = {
  /**
   * HTTPS origin of the OpenAI-compatible API, without /v1.
   */
  origin: string;
  /**
   * New key; omit to keep the stored one.
   */
  api_key?: string;
  resale_approval: string;
  daily_cost_limit_millicents: number;
  enabled: boolean;
};

