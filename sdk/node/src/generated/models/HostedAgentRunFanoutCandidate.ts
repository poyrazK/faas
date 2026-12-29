/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One try of a run's task.
 */
export type HostedAgentRunFanoutCandidate = {
  run_id: string;
  preset?: string;
  state: string;
  /**
   * Absent until the candidate is scored. `stopped` means it had already cost more than a candidate that passed, under `cheapest`.
   */
  verdict?: 'passed' | 'failed' | 'stopped';
  reason?: string;
  test_run_id?: string;
  model_spend_millicents: number;
};

