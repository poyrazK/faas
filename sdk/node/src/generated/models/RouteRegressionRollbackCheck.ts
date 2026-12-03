/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteRegressionCustomerRecovery } from './RouteRegressionCustomerRecovery.js';
/**
 * An attempted post-rollback verification. Each measured window starts at the rollback's fixed from time.
 */
export type RouteRegressionRollbackCheck = {
  until?: string;
  checked_at: string;
  status: 'waiting' | 'recovered' | 'still_regressed' | 'inconclusive';
  reason?: 'incomplete_telemetry' | 'sample_limited' | 'insufficient_requests' | 'uncertain_breach_count' | 'serving_release_changed' | 'route_budget_changed' | 'cutover_unavailable';
  requests?: number;
  customer_recovery?: RouteRegressionCustomerRecovery;
};

