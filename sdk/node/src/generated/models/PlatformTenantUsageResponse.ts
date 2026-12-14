/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PlatformTenantAIUsageResponse } from './PlatformTenantAIUsageResponse.js';
import type { PlatformTenantUsageBucketResponse } from './PlatformTenantUsageBucketResponse.js';
/**
 * Cross-app raw usage totals with app and consumer, surface, or JWT-rule attribution.
 */
export type PlatformTenantUsageResponse = {
  tenant_id: string;
  period_start: string;
  period_end: string;
  request_count: number;
  error_count: number;
  billable_units: number;
  buckets: Array<PlatformTenantUsageBucketResponse>;
  /**
   * AI gateway input plus output tokens the tenant used in the window; no cost (ADR-20261212122309).
   */
  ai_tokens?: number;
  /**
   * AI gateway use per integration and calling app, tokens only.
   */
  ai?: Array<PlatformTenantAIUsageResponse>;
  as_of: string;
};

