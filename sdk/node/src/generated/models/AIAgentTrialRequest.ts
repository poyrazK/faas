/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AITaskRolloutConfig } from './AITaskRolloutConfig.js';
/**
 * Request to prepare an agent trial against the app's task routes.
 */
export type AIAgentTrialRequest = {
  config: AITaskRolloutConfig;
  suite: {
    version: 1;
    order: number;
    refund_cents: number;
  };
  repeats: number;
  max_seconds: number;
  budget_millicents: number;
  id?: string;
  quote?: string;
  issued_at?: number;
};

