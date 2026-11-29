/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteRegressionCustomer } from './RouteRegressionCustomer.js';
import type { RouteRegressionCustomerSummary } from './RouteRegressionCustomerSummary.js';
/**
 * Which customers a route latency regression affected.
 */
export type RouteRegressionCustomerImpact = (RouteRegressionCustomerSummary & {
  customers?: Array<RouteRegressionCustomer>;
});

