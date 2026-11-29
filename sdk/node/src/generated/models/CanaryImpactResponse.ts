/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CanaryImpactRoute } from './CanaryImpactRoute.js';
/**
 * Latency budget impact of an active canary compared with the stable deployment.
 */
export type CanaryImpactResponse = {
  status: 'available' | 'inactive' | 'production_only' | 'stable_unavailable' | 'settling' | 'incomplete_telemetry' | 'sample_limited';
  canary_deployment_id: string;
  stable_deployment_id?: string;
  from?: string;
  until?: string;
  budget_ms: number;
  minimum_requests: number;
  more_routes: boolean;
  routes: Array<CanaryImpactRoute>;
};

