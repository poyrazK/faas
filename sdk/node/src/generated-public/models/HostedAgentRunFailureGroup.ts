/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Failed runs that ended the same way, with the newest run IDs.
 */
export type HostedAgentRunFailureGroup = {
  id: string;
  status: string;
  state: string;
  outcome_code?: string;
  message?: string;
  exit_code?: number;
  tool?: string;
  tool_status?: string;
  runs: number;
  tenants: number;
  first_seen_at: string;
  last_seen_at: string;
  first_version: number;
  last_version: number;
  run_ids: Array<string>;
};

