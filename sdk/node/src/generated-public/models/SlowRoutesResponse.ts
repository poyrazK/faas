/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RegressionImpactResponse } from './RegressionImpactResponse.js';
import type { SlowRoute } from './SlowRoute.js';
/**
 * Routes across a workspace ranked by requests over the latency budget.
 */
export type SlowRoutesResponse = {
  from: string;
  until: string;
  window_clamped: boolean;
  budget_ms: number;
  ingestion_pending: boolean;
  sample_truncated: boolean;
  more_routes: boolean;
  represented_requests: number;
  routes: Array<SlowRoute>;
  regression_impact?: RegressionImpactResponse;
};

