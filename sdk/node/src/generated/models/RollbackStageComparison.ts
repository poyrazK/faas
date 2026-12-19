/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RollbackRouteComparison } from './RollbackRouteComparison.js';
/**
 * Diagnostic comparison of the target and predecessor during a confirmed partial split.
 */
export type RollbackStageComparison = {
  route_generation: number;
  /**
   * Gateway confirmation that starts the observation period.
   */
  observe_after: string;
  /**
   * Observed or insufficient_evidence. This status is independent of the routing decision.
   */
  status: string;
  reason?: string;
  routes?: Array<RollbackRouteComparison>;
};

