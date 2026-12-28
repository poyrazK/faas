/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PlatformTenantFeatureAccess } from './PlatformTenantFeatureAccess.js';
/**
 * What the calling tenant has now.
 */
export type PlatformTenantSelfFeaturesResponse = {
  tenant_id: string;
  /**
   * False when the tenant has every feature.
   */
  restricted: boolean;
  features: Array<PlatformTenantFeatureAccess>;
  /**
   * When this answer may next change: a new plan starts or a granted feature ends.
   */
  next_change_at?: string;
};

