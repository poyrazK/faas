/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The requests that need a feature.
 */
export type CreatePlatformTenantFeatureRouteRequest = {
  /**
   * Method the route covers; every method when absent. GET covers HEAD.
   */
  method?: 'GET' | 'HEAD' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'OPTIONS';
  /**
   * Path glob, as in edge rules: a trailing * or ** covers everything below.
   */
  path: string;
  feature: string;
};

