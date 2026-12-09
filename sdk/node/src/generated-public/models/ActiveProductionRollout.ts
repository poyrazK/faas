/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProductionRolloutOutcome } from './ProductionRolloutOutcome.js';
import type { ReleaseComparisonEvidence } from './ReleaseComparisonEvidence.js';
import type { ReleaseTrafficSnapshot } from './ReleaseTrafficSnapshot.js';
/**
 * The current production rollout with its authoritative candidate and progression.
 */
export type ActiveProductionRollout = {
  /**
   * Production app slug.
   */
  app: string;
  /**
   * Exact app identity.
   */
  app_id: string;
  /**
   * Production deployment scope.
   */
  scope: 'default';
  status: 'idle' | 'rolling_out' | 'verifying';
  /**
   * Exact candidate deployment while active.
   */
  deployment_id?: string;
  /**
   * Promotion attempt for the active candidate.
   */
  promotion_attempt_id?: string;
  /**
   * Dashboard path for the exact candidate.
   */
  release_path?: string;
  current_traffic?: ReleaseTrafficSnapshot;
  comparison?: ReleaseComparisonEvidence;
  last_outcome?: ProductionRolloutOutcome;
};

