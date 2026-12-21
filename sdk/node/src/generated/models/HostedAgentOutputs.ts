/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { HostedAgentOutcome } from './HostedAgentOutcome.js';
/**
 * The result, files and log tail of a finished hosted run.
 */
export type HostedAgentOutputs = {
  result?: any;
  log_tail: string;
  log_truncated: boolean;
  files: Array<{
    name: string;
    size: number;
    sha256: string;
  }>;
  deliveries?: Array<{
    type: string;
    state: string;
    attempts: number;
    url?: string;
    truncated?: boolean;
    outcome?: HostedAgentOutcome;
    finished_at?: string;
  }>;
};

