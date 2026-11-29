/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteRegressionCustomerRecovery } from './RouteRegressionCustomerRecovery.js';
import type { RouteRegressionIdentityCoverage } from './RouteRegressionIdentityCoverage.js';
/**
 * Saved customer counts and identity coverage for the opening comparison.
 */
export type RouteRegressionCustomerSummary = {
  group_by: 'tenant' | 'consumer';
  status: 'available' | 'unavailable';
  baseline?: RouteRegressionIdentityCoverage;
  affected?: RouteRegressionIdentityCoverage;
  comparable_customers: number;
  affected_customers: number;
  details_truncated?: boolean;
  recovery?: RouteRegressionCustomerRecovery;
};

