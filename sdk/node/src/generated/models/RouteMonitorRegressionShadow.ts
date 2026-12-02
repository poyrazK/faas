/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteMonitorRegressionIncident } from './RouteMonitorRegressionIncident.js';
/**
 * Latest silent regression evaluation for the serving deployment and saved route budgets.
 */
export type RouteMonitorRegressionShadow = {
  deployment_id: string;
  revision: number;
  evaluated_at: string;
  window_until: string;
  status: 'available' | 'incomplete_telemetry' | 'sample_limited';
  scored_routes: number;
  incidents: Array<RouteMonitorRegressionIncident>;
};

