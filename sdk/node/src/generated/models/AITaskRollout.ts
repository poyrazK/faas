/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AITaskRolloutConfig } from './AITaskRolloutConfig.js';
/**
 * A task rollout and its current state.
 */
export type AITaskRollout = {
  id: string;
  config: AITaskRolloutConfig;
  agent_run?: string;
  prompt: string;
  control_revision: string;
  candidate_revision: string;
  starts_at: string;
  closes_at: string;
  state: 'running' | 'promoted' | 'stopped';
  reason: string;
  revision: number;
  decided_at: string | null;
};

