/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteMonitorRegressionWindow } from './RouteMonitorRegressionWindow.js';
import type { RouteRegressionImpact } from './RouteRegressionImpact.js';
import type { RouteRegressionPathSample } from './RouteRegressionPathSample.js';
/**
 * Route latency after a rollback compared with the healthy reference.
 */
export type RouteRegressionRollbackComparison = {
  window: RouteMonitorRegressionWindow;
  impact?: RouteRegressionImpact;
  paths?: Array<RouteRegressionPathSample>;
};

