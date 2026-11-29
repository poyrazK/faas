/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteHealthCanaryImpactRoute } from './RouteHealthCanaryImpactRoute.js';
/**
 * Advisory route budget evidence sampled when a rollout decision was saved.
 */
export type RouteHealthCanaryImpactEvidence = {
  status: 'available' | 'settling' | 'stable_unavailable' | 'incomplete_telemetry' | 'sample_limited' | 'capture_unavailable';
  canary_deployment_id: string;
  stable_deployment_id?: string;
  from?: string;
  until?: string;
  minimum_requests: number;
  routes: Array<RouteHealthCanaryImpactRoute>;
};

