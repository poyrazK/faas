/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { HostedAgentRunFailureGroup } from './HostedAgentRunFailureGroup.js';
/**
 * A hosted agent's failed runs of recent days, grouped by how they failed.
 */
export type HostedAgentRunFailures = {
  agent: string;
  days: number;
  finished_runs: number;
  failed_runs: number;
  grouped_runs: number;
  groups: Array<HostedAgentRunFailureGroup>;
};

