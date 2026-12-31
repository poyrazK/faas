/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { HostedAgentRunFanoutCandidate } from './HostedAgentRunFanoutCandidate.js';
/**
 * The candidates of a run that tries its task several times, and which one won.
 */
export type HostedAgentRunFanout = {
  pick: 'cheapest' | 'first' | 'escalate' | 'judge';
  /**
   * How many candidates it may run. Under `escalate`, `candidates` lists only those that were started.
   */
  count?: number;
  /**
   * Model spend cap for all the runs together.
   */
  ai_budget_millicents?: number;
  candidates: Array<HostedAgentRunFanoutCandidate>;
  judge_run_id?: string;
  winner_run_id?: string;
  /**
   * The winner a person replaced. Absent when nobody did, or when no candidate had passed.
   */
  automatic_winner_run_id?: string;
  /**
   * How the winner was found. `only` means one candidate passed; `person` means it was chosen after the run had ended.
   */
  picked_by?: 'only' | 'cheapest' | 'first' | 'judge' | 'person';
  reason?: string;
};

