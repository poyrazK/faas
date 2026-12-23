/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Limits that apply across all messages of a session.
 */
export type WorkflowAgentSessionBudget = {
  maxRuns?: number;
  maxTokens?: number;
  maxToolCalls?: number;
  maxSandboxJobs?: number;
  maxCostUSD?: number;
};

