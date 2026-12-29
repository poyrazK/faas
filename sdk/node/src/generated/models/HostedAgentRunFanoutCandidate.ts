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
   * Absent until the candidate is scored.
   */
  verdict?: 'passed' | 'failed';
  reason?: string;
  test_run_id?: string;
  model_spend_millicents: number;
};

