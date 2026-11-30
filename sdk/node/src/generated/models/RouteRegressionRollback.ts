/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteRegressionRollbackCheck } from './RouteRegressionRollbackCheck.js';
import type { RouteRegressionRollbackComparison } from './RouteRegressionRollbackComparison.js';
/**
 * Verification across up to four settled production windows after a completed rollback.
 */
export type RouteRegressionRollback = {
  operation_id: string;
  deployment_id: string;
  cutover_at: string;
  from: string;
  until: string;
  status: 'waiting' | 'recovered' | 'still_regressed' | 'inconclusive';
  reason?: 'incomplete_telemetry' | 'sample_limited' | 'insufficient_requests' | 'uncertain_breach_count' | 'serving_release_changed' | 'route_budget_changed' | 'cutover_unavailable';
  checked_at?: string;
  comparison?: RouteRegressionRollbackComparison;
  /**
   * A route or retained customer verdict still needs further observation.
   */
  follow_up_pending?: boolean;
  checks?: Array<RouteRegressionRollbackCheck>;
};

