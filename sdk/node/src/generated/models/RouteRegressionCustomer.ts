/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteRegressionCustomerSample } from './RouteRegressionCustomerSample.js';
export type RouteRegressionCustomer = {
  customer_id: string;
  baseline: RouteRegressionCustomerSample;
  affected: RouteRegressionCustomerSample;
  rollback?: RouteRegressionCustomerSample;
  rollback_status?: 'recovered' | 'still_affected' | 'unverified';
  /**
   * End of the settled window used for this customer sample.
   */
  rollback_until?: string;
};

