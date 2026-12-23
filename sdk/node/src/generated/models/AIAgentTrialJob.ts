/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AIAgentTrialArm } from './AIAgentTrialArm.js';
import type { AIAgentTrialRequest } from './AIAgentTrialRequest.js';
import type { AIAgentTrialTarget } from './AIAgentTrialTarget.js';
import type { AITaskAgentPins } from './AITaskAgentPins.js';
/**
 * Prepared agent trial and its arms.
 */
export type AIAgentTrialJob = {
  state: 'ready' | 'pending' | 'running' | 'done' | 'interrupted';
  stale?: boolean;
  plan: {
    request: AIAgentTrialRequest;
    pins: AITaskAgentPins;
    control: AIAgentTrialTarget;
    candidate: AIAgentTrialTarget;
    prompt_sha256: string;
    schema_sha256: string;
    recipe_sha256: string;
    max_calls: number;
    max_millicents: number;
  };
  report?: {
    source: 'model_simulation';
    action: 'hold' | 'inconclusive' | 'consider_manual_canary';
    stop?: string;
    calls: number;
    control: AIAgentTrialArm;
    candidate: AIAgentTrialArm;
  };
};

