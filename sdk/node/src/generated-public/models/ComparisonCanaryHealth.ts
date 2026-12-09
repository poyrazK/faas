/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RolloutDecision } from './RolloutDecision.js';
/**
 * Latest recorded canary observation for the exact candidate and predecessor. The current production split is a separate snapshot.
 */
export type ComparisonCanaryHealth = {
  candidate_deployment_id: string;
  predecessor_deployment_id: string;
  status: 'pending' | 'current' | 'stale' | 'historical';
  /**
   * Rollout rule holding the observed current step.
   */
  hold_rule?: string;
  observation?: RolloutDecision;
  observation_audit_id?: string;
  /**
   * Candidate share of sampled production requests across the exact pair. Synthetic probes are excluded.
   */
  observed_traffic_percent?: number;
  sample_status?: 'observed' | 'insufficient';
};

