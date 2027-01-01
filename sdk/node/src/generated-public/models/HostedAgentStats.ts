/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { HostedAgentPresetStats } from './HostedAgentPresetStats.js';
import type { HostedAgentScoreStats } from './HostedAgentScoreStats.js';
import type { HostedAgentToolStats } from './HostedAgentToolStats.js';
import type { HostedAgentVersionStats } from './HostedAgentVersionStats.js';
/**
 * How a hosted agent's finished runs went since a time, by version and by tool.
 */
export type HostedAgentStats = {
  agent: string;
  since: string;
  runs: number;
  versions: Array<HostedAgentVersionStats>;
  tool_runs: number;
  tools: Array<HostedAgentToolStats>;
  scores?: Array<HostedAgentScoreStats>;
  presets?: Array<HostedAgentPresetStats>;
};

