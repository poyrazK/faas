/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { HostedAgentOutcome } from './HostedAgentOutcome.js';
import type { HostedAgentRunCheckpoints } from './HostedAgentRunCheckpoints.js';
import type { HostedAgentRunFanout } from './HostedAgentRunFanout.js';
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
  /**
   * The run succeeded but wrote no `result.json` and no output file. Absent otherwise, and for a conversation's runs, which answer with a reply.
   */
  no_result?: boolean;
  usage?: HostedAgentRunUsage;
  /**
   * The W3C trace context (`traceparent`) of the request that started the run, when it carried one.
   */
  caller?: {
    trace_id: string;
    span_id: string;
  };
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
  fanout?: HostedAgentRunFanout;
  /**
   * Set on a run that another run started as part of its fan-out.
   */
  fanout_member?: {
    run_id: string;
    role: 'candidate' | 'test' | 'judge';
  };
  /**
   * The step of `continued_from` this run went back to. Absent when it continues from that run's end.
   */
  continued_from_step?: number;
  /**
   * Tool calls the earlier run finished after `continued_from_step`, which going back did not undo. Absent when that run's timeline cannot tell.
   */
  tool_calls_after_step?: number;
  checkpoints?: HostedAgentRunCheckpoints;
  /**
   * The script the run follows in place of its agent's harness, as it was when the run was created. Only reading one run returns it.
   */
  script?: {
    name: string;
    revision: number;
    state: 'running' | 'completed' | 'stopped' | 'interrupted';
    /**
     * The step at which a stopped script was. The run's outcome says why.
     */
    stopped_at_step?: string;
  };
  /**
   * True when the run started with text an outsider may have written. Only reading one run sets it.
   */
  input_untrusted?: boolean;
};

