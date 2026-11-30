/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RegressionImpactRoute } from './RegressionImpactRoute.js';
/**
 * Routes affected by a latency regression and how many requests went over budget.
 */
export type RegressionImpactResponse = {
  previous_from: string;
  current_from: string;
  until: string;
  compared_routes: number;
  insufficient_baselines: number;
  incomplete_telemetry: number;
  more_routes: boolean;
  routes: Array<RegressionImpactRoute>;
};

