/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { HostedAgentFanoutJudge } from './HostedAgentFanoutJudge.js';
import type { HostedAgentTestExpect } from './HostedAgentTestExpect.js';
/**
 * Runs the task several times and keeps one result.
 */
export type HostedAgentFanout = {
  extend?: boolean;
  count?: number;
  variants?: Array<string>;
  checks?: Array<HostedAgentTestExpect>;
  test?: string;
  pick?: string;
  retry?: string;
  ai_budget_millicents?: number;
  judge?: HostedAgentFanoutJudge;
};

