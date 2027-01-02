/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { HostedAgentCapabilityPolicy } from './HostedAgentCapabilityPolicy.js';
import type { HostedAgentDelivery } from './HostedAgentDelivery.js';
import type { HostedAgentFanout } from './HostedAgentFanout.js';
import type { HostedAgentHarness } from './HostedAgentHarness.js';
import type { HostedAgentMemory } from './HostedAgentMemory.js';
import type { HostedAgentScoring } from './HostedAgentScoring.js';
/**
 * A hosted agent's name and the settings of its first version.
 */
export type CreateHostedAgentRequest = {
  name: string;
  description?: string;
  harness: HostedAgentHarness;
  prompt_template?: string;
  ram_mb?: number;
  timeout_sec?: number;
  integrations?: Record<string, string>;
  ai_budget_millicents?: number;
  deliveries?: Array<HostedAgentDelivery>;
  pause_during_model_calls?: boolean;
  capability_policy?: HostedAgentCapabilityPolicy;
  record_content?: boolean;
  keep_workspace?: boolean;
  loop_limit?: number;
  fanout?: HostedAgentFanout;
  memory?: HostedAgentMemory;
  scoring?: HostedAgentScoring;
  checkpoints?: boolean;
  result_schema?: any;
};

