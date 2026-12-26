/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DebugRouteSelector } from './DebugRouteSelector.js';
/**
 * Observed route failures and their confidence classification.
 */
export type DebugRouteFinding = {
  route: DebugRouteSelector;
  request_count: number;
  server_errors: number;
  reason: 'http_5xx_threshold_met' | 'insufficient_traffic' | 'insufficient_error_samples' | 'route_attribution_incomplete';
};

