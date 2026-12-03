/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteMonitorRegressionIncident } from './RouteMonitorRegressionIncident.js';
import type { RouteRegressionPathSample } from './RouteRegressionPathSample.js';
/**
 * Route latency measured over one window of a regression.
 */
export type RouteRegressionSnapshot = {
  saved_at: string;
  incident: RouteMonitorRegressionIncident;
  baseline_paths?: Array<RouteRegressionPathSample>;
  current_paths?: Array<RouteRegressionPathSample>;
};

