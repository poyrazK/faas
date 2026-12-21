/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CustomerHealthReason } from './CustomerHealthReason.js';
/**
 * A tenant's own health score: 100 minus the points each reason cost.
 */
export type PlatformTenantSelfHealthResponse = {
  tenant_id: string;
  score: number;
  /**
   * healthy from 70, at_risk from 40, critical below; unknown with too little data.
   */
  band: 'healthy' | 'at_risk' | 'critical' | 'unknown';
  /**
   * What cost the score points, largest first, at most 5.
   */
  reasons: Array<CustomerHealthReason>;
  /**
   * When the score was computed; absent while unknown.
   */
  computed_at?: string;
};

