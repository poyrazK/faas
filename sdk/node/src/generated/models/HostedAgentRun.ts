/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { HostedAgentOutcome } from './HostedAgentOutcome.js';
import type { HostedAgentRunOutcomeCheck } from './HostedAgentRunOutcomeCheck.js';
import type { HostedAgentRunUsage } from './HostedAgentRunUsage.js';
import type { HostedAgentRunWorkspace } from './HostedAgentRunWorkspace.js';
/**
 * A run of a hosted agent.
 */
export type HostedAgentRun = {
  id: string;
  agent: string;
  agent_id: string;
  agent_version: number;
  trigger: string;
  tenant?: string;
  dedupe_key?: string;
  checkout?: {
    repository: string;
    commit: string;
    installation_id?: number;
  };
  github?: {
    repository: string;
    number: number;
    installation_id?: number;
  };
  /**
   * The agent context whose drives the run's VM gets, as name or name@version.
   */
  context?: string;
  /**
   * `verifying`: the agent finished, and Gregale waits for its outcome checks.
   */
  state: 'queued' | 'starting' | 'running' | 'verifying' | 'delivering' | 'succeeded' | 'failed' | 'cancelled' | 'timed_out' | 'out_of_memory';
  ram_mb?: number;
  timeout_sec: number;
  attempt: number;
  queued_at: string;
  started_at?: string;
  running_at?: string;
  cancel_requested_at?: string;
  finished_at?: string;
  outcome?: HostedAgentOutcome;
  usage?: HostedAgentRunUsage;
  /**
   * The finished run this run continues.
   */
  continued_from?: string;
  workspace?: HostedAgentRunWorkspace;
  /**
   * What the run's required outcome checks say together. Absent when its agent version declares none, so its success says only that the agent finished.
   */
  outcome_check_status?: 'pending' | 'passed' | 'failed' | 'unavailable' | 'skipped' | 'cancelled';
  /**
   * The run's outcome checks. Only reading one run returns them.
   */
  outcome_checks?: Array<HostedAgentRunOutcomeCheck>;
};

