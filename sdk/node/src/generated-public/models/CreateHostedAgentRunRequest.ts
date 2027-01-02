/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { HostedAgentCheckout } from './HostedAgentCheckout.js';
import type { HostedAgentFanout } from './HostedAgentFanout.js';
import type { HostedAgentGitHubTarget } from './HostedAgentGitHubTarget.js';
/**
 * The input of a run. Without a version, the run uses the latest one.
 */
export type CreateHostedAgentRunRequest = {
  tenant?: string;
  version?: number;
  prompt?: string;
  inputs?: any;
  dedupe_key?: string;
  checkout?: HostedAgentCheckout;
  context?: string;
  github?: HostedAgentGitHubTarget;
  input_untrusted?: boolean;
  continue_from?: string;
  fanout?: HostedAgentFanout;
  from_step?: number;
  ai_budget_millicents?: number;
};

