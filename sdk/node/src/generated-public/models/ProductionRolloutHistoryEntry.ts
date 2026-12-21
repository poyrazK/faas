/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProductionRolloutInvestigation } from './ProductionRolloutInvestigation.js';
import type { ProductionRolloutOutcome } from './ProductionRolloutOutcome.js';
/**
 * One production rollout attempt with its target release and outcome.
 */
export type ProductionRolloutHistoryEntry = (ProductionRolloutOutcome & {
  /**
   * Signed-in dashboard path for the exact promotion attempt.
   */
  attempt_path: string;
  investigation?: ProductionRolloutInvestigation;
});

