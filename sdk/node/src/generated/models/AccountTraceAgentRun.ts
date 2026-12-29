/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A hosted agent run that belongs to a trace.
 */
export type AccountTraceAgentRun = {
  id: string;
  agent: string;
  agent_version: number;
  state: string;
  /**
   * `own`: the trace is the run's, and its requests were made by the run's tools. `started`: a request of the trace started the run.
   */
  relation: 'own' | 'started';
  queued_at: string;
  finished_at?: string;
};

