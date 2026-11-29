/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteRegressionCustomerImpact } from './RouteRegressionCustomerImpact.js';
import type { RouteRegressionRollback } from './RouteRegressionRollback.js';
import type { RouteRegressionSnapshot } from './RouteRegressionSnapshot.js';
/**
 * Saved record of a route latency regression, kept independently of request retention.
 */
export type RouteRegressionEvidence = {
  deployment_id: string;
  first: RouteRegressionSnapshot;
  updates: Array<RouteRegressionSnapshot>;
  superseded_at?: string;
  superseded_by_deployment_id?: string;
  rollback?: RouteRegressionRollback;
  customer_impact?: RouteRegressionCustomerImpact;
};

