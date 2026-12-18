/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { WorkflowAgentSessionBudget } from './WorkflowAgentSessionBudget.js';
import type { WorkflowAgentTurn } from './WorkflowAgentTurn.js';
/**
 * A persistent agent session with its state, turns, budget and usage.
 */
export type WorkflowAgentSession = {
  id: string;
  state: 'ready' | 'running' | 'exhausted' | 'incomplete' | 'closed' | 'expired';
  expiresAt: string;
  budget: WorkflowAgentSessionBudget;
  snapshotId?: string;
  turns: Array<WorkflowAgentTurn>;
  used: {
    tokens: number;
    estimatedCostUSD: number;
    toolCalls: number;
    sandboxJobs: number;
  };
};

