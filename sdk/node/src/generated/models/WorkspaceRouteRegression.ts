/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteMonitorRegressionIncident } from './RouteMonitorRegressionIncident.js';
import type { RouteRegressionCustomerSummary } from './RouteRegressionCustomerSummary.js';
import type { RouteRegressionRollback } from './RouteRegressionRollback.js';
/**
 * One route latency regression and the app it was detected on.
 */
export type WorkspaceRouteRegression = {
  /**
   * Slug of the app the regression was detected on.
   */
  app: string;
  deployment_id: string;
  incident: RouteMonitorRegressionIncident;
  /**
   * Latest saved outcome in the history view.
   */
  outcome?: 'open' | 'waiting' | 'still_regressed' | 'recovered' | 'inconclusive' | 'superseded';
  /**
   * Latest saved update in the history view.
   */
  updated_at?: string;
  rollback?: RouteRegressionRollback;
  customer_impact?: RouteRegressionCustomerSummary;
};

