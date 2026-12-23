/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One grant of a feature to a tenant. An ended grant stays listed.
 */
export type PlatformTenantFeatureGrantResponse = {
  feature: string;
  /**
   * Who made it: api:<key id> or dashboard:<account id>.
   */
  granted_by: string;
  active: boolean;
  expires_at?: string;
  created_at: string;
};

