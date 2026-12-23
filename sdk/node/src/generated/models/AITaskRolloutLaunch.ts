/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AITaskRolloutConfig } from './AITaskRolloutConfig.js';
/**
 * Request to launch a task rollout from a reviewed plan.
 */
export type AITaskRolloutLaunch = (AITaskRolloutConfig & {
  /**
   * Required instead of ci when agent checks are enabled.
   */
  agent_receipt?: string;
});

