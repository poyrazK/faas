/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { HostedAgentOutcome } from './HostedAgentOutcome.js';
/**
 * One outcome check of a hosted run, declared in the agent's gregale.yaml.
 */
export type HostedAgentRunOutcomeCheck = {
  name: string;
  state: 'pending' | 'passed' | 'failed' | 'unavailable' | 'skipped' | 'cancelled';
  /**
   * True when the check is only reported and never changes how the run ends. Absent otherwise.
   */
  advisory?: boolean;
  /**
   * How often the check was tried.
   */
  attempts: number;
  outcome?: HostedAgentOutcome;
  finished_at?: string;
};

