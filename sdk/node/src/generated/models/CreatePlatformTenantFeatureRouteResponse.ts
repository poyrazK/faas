/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PlatformTenantFeatureRouteResponse } from './PlatformTenantFeatureRouteResponse.js';
/**
 * The new feature route, and what still lets customers past it.
 */
export type CreatePlatformTenantFeatureRouteResponse = {
  route: PlatformTenantFeatureRouteResponse;
  /**
   * Plans without a feature list; their customers have every feature.
   */
  unrestricted_plans: Array<string>;
  warnings: Array<string>;
};

