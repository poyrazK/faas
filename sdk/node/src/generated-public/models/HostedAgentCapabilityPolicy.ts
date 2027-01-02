/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { HostedAgentCallerTool } from './HostedAgentCallerTool.js';
import type { HostedAgentCapabilityBudgets } from './HostedAgentCapabilityBudgets.js';
import type { HostedAgentCapabilityTool } from './HostedAgentCapabilityTool.js';
import type { HostedAgentToolLimit } from './HostedAgentToolLimit.js';
import type { HostedAgentToolRule } from './HostedAgentToolRule.js';
/**
 * Which tools a version's runs may call, and when a person must approve a call.
 */
export type HostedAgentCapabilityPolicy = {
  tools?: Array<HostedAgentCapabilityTool>;
  budgets?: HostedAgentCapabilityBudgets;
  sensitive?: Array<string>;
  taint_mode?: string;
  web?: any;
  caller_tools?: Array<HostedAgentCallerTool>;
  rules?: Array<HostedAgentToolRule>;
  limits?: Array<HostedAgentToolLimit>;
  unattended?: boolean;
};

