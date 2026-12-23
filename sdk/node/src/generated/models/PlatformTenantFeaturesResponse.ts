/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PlatformTenantFeatureAccess } from './PlatformTenantFeatureAccess.js';
import type { PlatformTenantFeatureGrantResponse } from './PlatformTenantFeatureGrantResponse.js';
/**
 * What a tenant has now.
 */
export type PlatformTenantFeaturesResponse = {
  tenant_id: string;
  /**
   * False without a plan in effect, or on a plan without a feature list: the tenant has every feature.
   */
  restricted: boolean;
  features: Array<PlatformTenantFeatureAccess>;
  grants: Array<PlatformTenantFeatureGrantResponse>;
  /**
   * When an assigned plan starts or a grant ends; absent when neither is ahead.
   */
  next_change_at?: string;
};

