/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A tenant's AI gateway use through one integration from one app in the window. app_id is absent for a caller outside Gregale.
 */
export type PlatformTenantAIUsageResponse = {
  integration_id: string;
  app_id?: string;
  requests: number;
  input_tokens: number;
  output_tokens: number;
};

