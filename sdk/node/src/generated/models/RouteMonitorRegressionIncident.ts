/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteMonitorRegressionWindow } from './RouteMonitorRegressionWindow.js';
/**
 * A route's latest regression, ordered by conservative estimated impact among open incidents.
 */
export type RouteMonitorRegressionIncident = {
  id: string;
  method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'HEAD' | 'OPTIONS';
  path: string;
  budget_ms: number;
  status: 'open' | 'recovered';
  opened_at: string;
  /**
   * Serving release that produced the saved baseline when it differs from the observed release.
   */
  baseline_deployment_id?: string;
  baseline: RouteMonitorRegressionWindow;
  current: RouteMonitorRegressionWindow;
  expected_min: number;
  expected_max: number;
  excess_min: number;
  excess_max: number;
};

