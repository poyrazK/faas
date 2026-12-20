/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A session in the history list, without answers.
 */
export type WorkflowAgentSessionSummary = {
  id: string;
  /**
   * First 100 characters of the first user message.
   */
  title: string;
  createdAt: string;
  state: 'ready' | 'running' | 'exhausted' | 'incomplete' | 'closed' | 'expired';
  count: number;
};

