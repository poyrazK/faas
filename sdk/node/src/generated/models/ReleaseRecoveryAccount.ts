/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Release recovery account.
 */
export type ReleaseRecoveryAccount = {
  customer_id: string;
  name?: string;
  external_ref?: string;
  /**
   * First completion matching the missed step during the observed window.
   */
  recovered_at?: string;
};

