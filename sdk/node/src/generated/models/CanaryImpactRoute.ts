/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CanaryImpactRange } from './CanaryImpactRange.js';
import type { ExecutionPathHistoryStats } from './ExecutionPathHistoryStats.js';
/**
 * Estimated latency budget breaches the canary added on one route.
 */
export type CanaryImpactRoute = {
  route: string;
  method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'HEAD' | 'OPTIONS';
  status: 'increase' | 'uncertain' | 'no_increase' | 'insufficient_samples';
  /**
   * Requests before restricting to minutes with traffic on both sides.
   */
  observed_canary_requests: number;
  canary: ExecutionPathHistoryStats;
  stable: ExecutionPathHistoryStats;
  matched_minutes: Array<string>;
  expected?: CanaryImpactRange;
  impact?: CanaryImpactRange;
};

