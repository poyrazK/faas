/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteTrafficWindow } from './RouteTrafficWindow.js';
/**
 * Observed traffic and delivery coverage for one gateway route in the effective window.
 */
export type RouteTraffic = {
  app_id: string;
  scope?: string;
  environment_id?: string;
  method: string;
  path: string;
  from: string;
  until: string;
  telemetry_complete?: boolean;
  telemetry_gaps?: Array<string>;
  requests?: number;
  error_rate_pct?: number;
  p95_ms?: number;
  last_observed_at?: string;
  previous?: RouteTrafficWindow;
};

