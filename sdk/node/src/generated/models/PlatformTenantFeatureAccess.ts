/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One feature and whether the tenant has it.
 */
export type PlatformTenantFeatureAccess = {
  key: string;
  name: string;
  allowed: boolean;
  /**
   * Why the tenant has it; absent when it does not.
   */
  source?: 'plan' | 'grant' | 'unrestricted';
};

