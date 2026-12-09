/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RegressionIncidentRepair } from './RegressionIncidentRepair.js';
import type { RegressionIncidentSample } from './RegressionIncidentSample.js';
/**
 * The deployment comparison recorded when the 5xx regression was detected.
 */
export type RegressionIncident = {
  app_id: string;
  deployment_id: string;
  baseline_deployment_id: string;
  /**
   * The exact route label tracked by the detector.
   */
  route: string;
  kind: 'errors' | 'latency_and_errors';
  window_start: string;
  window_end: string;
  request_count: number;
  baseline_request_count: number;
  error_count: number;
  baseline_error_count: number;
  error_rate_pct: number;
  baseline_error_rate_pct: number;
  sample?: RegressionIncidentSample;
  repair?: RegressionIncidentRepair;
};

