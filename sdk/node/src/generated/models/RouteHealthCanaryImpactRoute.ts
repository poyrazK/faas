/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CanaryImpactRange } from './CanaryImpactRange.js';
export type RouteHealthCanaryImpactRoute = {
  method: string;
  path: string;
  budget_ms: number;
  status: 'increase' | 'no_increase' | 'uncertain' | 'insufficient_samples';
  observed_canary_requests: number;
  matched_canary_requests: number;
  matched_stable_requests: number;
  matched_minute_offsets: Array<number>;
  expected?: CanaryImpactRange;
  impact?: CanaryImpactRange;
};

