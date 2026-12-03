/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ExecutionPathHistoryStats } from './ExecutionPathHistoryStats.js';
/**
 * Requests over the latency budget on one route during a regression.
 */
export type RegressionImpactRoute = {
  app: string;
  route: string;
  method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'HEAD' | 'OPTIONS' | 'OTHER';
  status: 'regression' | 'uncertain' | 'insufficient_baseline' | 'incomplete_telemetry';
  previous: ExecutionPathHistoryStats;
  current: ExecutionPathHistoryStats;
};

