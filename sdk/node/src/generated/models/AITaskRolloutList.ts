/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AITaskRollout } from './AITaskRollout.js';
/**
 * Task rollouts of an app.
 */
export type AITaskRolloutList = {
  items: Array<AITaskRollout>;
  planner_enabled?: boolean;
  agent_checks_enabled?: boolean;
  agent_trials_enabled?: boolean;
  quality_cost_enabled?: boolean;
  fallback_analysis_enabled?: boolean;
};

