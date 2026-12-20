/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AITaskConfig } from './AITaskConfig.js';
/**
 * Arms, split and stop rules of a task rollout.
 */
export type AITaskRolloutConfig = (AITaskConfig & {
  deployment_id: string;
  prompt_id: string;
  prompt_version: number;
  enrollment_minutes: number;
  /**
   * Optional maximum drop in passes per 100 assigned tasks. Fixed at launch for observation only.
   */
  max_pass_loss_pp?: number;
  success_rule: string;
  comparison_id?: string;
  ci?: {
    run: string;
    suite: string;
    version: number;
    digest: string;
    /**
     * Operator attestation for this reviewed manifest.
     */
    passed: boolean;
  };
});

