/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PromotionServingVerifications } from './PromotionServingVerifications.js';
import type { RollbackOperation } from './RollbackOperation.js';
/**
 * The most recent accepted guarded promotion for this exact deployment, with its recorded observations.
 */
export type ReleasePromotionEvidence = {
  attempt_id: string;
  accepted_at: string;
  predecessor_deployment_id: string;
  verification?: PromotionServingVerifications;
  /**
   * Checked rollback of this exact promotion to its recorded predecessor.
   */
  rollback?: RollbackOperation;
};

