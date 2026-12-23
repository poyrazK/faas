/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One feature route.
 */
export type PlatformTenantFeatureRouteResponse = {
  id: string;
  /**
   * Absent when the route covers every method.
   */
  method?: 'GET' | 'HEAD' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'OPTIONS';
  path: string;
  feature: string;
  created_at: string;
};

